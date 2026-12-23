package api

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// OptOutLabel on a container keeps the auto-monitor away from it.
const OptOutLabel = "noct.monitor"

const maxContainers = 50 // DockerConfig.containers maxItems

const minUptime = 10 * time.Minute // a new container runs this long before it gets a monitor

// WatchContainers creates a docker monitor for each new container (DOCKER_AUTO_MONITOR).
// It polls the container list every interval, which needs only the CONTAINERS permission
// of a socket proxy, unlike the event stream.
//
// Rules:
//   - On the very first run every existing container is recorded as seen and gets
//     nothing, so turning the feature on does not flood the dashboard.
//   - A new container gets a monitor once it has been running for minUptime without a
//     restart, so CI jobs and other one-off containers are skipped.
//   - A name is handled once (store table docker_seen): deleting an auto-created monitor
//     does not bring it back, and a container that already has a monitor is left alone.
//   - The label noct.monitor=false opts a container out.
//   - A new container of a Compose project that already has a group monitor joins it.
//     With byProject, the first new container of a project starts such a group.
func (s *Server) WatchContainers(ctx context.Context, interval time.Duration, byProject bool) {
	w := &containerWatch{s: s, byProject: byProject}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := w.poll(ctx, time.Now()); err != nil && ctx.Err() == nil {
			s.Log.Warn("auto-monitor", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type containerWatch struct {
	s         *Server
	byProject bool
}

func (w *containerWatch) poll(ctx context.Context, now time.Time) error {
	s := w.s
	list, err := s.Docker.List(ctx)
	if err != nil {
		return err
	}
	q := store.New(s.Store.R)
	seenList, err := q.ListDockerSeen(ctx)
	if err != nil {
		return err
	}
	mark := func(name string) error {
		return store.New(s.Store.W).AddDockerSeen(ctx, store.AddDockerSeenParams{Name: name, SeenAt: now.UnixMilli()})
	}
	if len(seenList) == 0 {
		// "" is no container name; it records that this first run happened even when
		// the host has no containers yet.
		if err := mark(""); err != nil {
			return err
		}
		for _, c := range list {
			if err := mark(c.Name); err != nil {
				return err
			}
		}
		s.Log.Info("auto-monitor: recorded existing containers", "count", len(list))
		return nil
	}
	seen := make(map[string]bool, len(seenList))
	for _, n := range seenList {
		seen[n] = true
	}
	project := make(map[string]string, len(list))
	for _, c := range list {
		project[c.Name] = c.Project()
	}

	for _, c := range list {
		if seen[c.Name] || c.State != "running" || c.Labels[OptOutLabel] == "false" {
			continue
		}
		st, err := s.Docker.Inspect(ctx, c.Name)
		if errors.Is(err, docker.ErrNotFound) || errors.Is(err, docker.ErrInvalidName) {
			continue // removed since the list, or a name no monitor can have
		}
		if err != nil {
			return err
		}
		if now.Sub(st.StartedAt) < minUptime {
			continue // check again next poll
		}
		if err := w.add(ctx, c.Name, project); err != nil {
			return err
		}
		if err := mark(c.Name); err != nil {
			return err
		}
	}
	return nil
}

// add puts a new container under a monitor: none if it already has one, its project's
// group if there is one, or a monitor of its own. project maps the names of all current
// containers to their Compose project.
func (w *containerWatch) add(ctx context.Context, name string, project map[string]string) error {
	// Read again for every container: the previous one may have started the group.
	rows, err := store.New(w.s.Store.R).ListMonitors(ctx)
	if err != nil {
		return err
	}
	proj := project[name]
	var group *store.Monitor
	for i, r := range rows {
		if r.Type != string(Docker) {
			continue
		}
		c, err := check.Decode(r.Type, r.Config)
		if err != nil {
			continue
		}
		names := c.Docker.Containers
		if slices.Contains(names, name) {
			return nil
		}
		isGroup := len(names) > 1 || (w.byProject && r.Name == proj)
		if group == nil && proj != "" && isGroup && len(names) < maxContainers && onlyProject(names, proj, project) {
			group = &rows[i]
		}
	}
	switch {
	case group != nil:
		return w.s.joinGroup(ctx, *group, name)
	case w.byProject && proj != "":
		return w.s.autoMonitor(ctx, proj, name)
	default:
		return w.s.autoMonitor(ctx, name, name)
	}
}

// onlyProject reports whether the containers in names that exist now all belong to proj,
// and at least one does. A group the user mixed from several projects is left alone.
func onlyProject(names []string, proj string, project map[string]string) bool {
	found := false
	for _, n := range names {
		p, exists := project[n]
		if exists && p != proj {
			return false
		}
		found = found || exists
	}
	return found
}

// joinGroup adds a container to a group monitor through the same path as PUT.
func (s *Server) joinGroup(ctx context.Context, row store.Monitor, container string) error {
	m, err := s.toMonitor(ctx, row)
	if err != nil {
		return err
	}
	in := MonitorInput{
		Name: m.Name, Type: m.Type, Docker: &DockerConfig{Containers: append(m.Docker.Containers, container)},
		IntervalSeconds: &m.IntervalSeconds, RetryIntervalSeconds: m.RetryIntervalSeconds, TimeoutSeconds: &m.TimeoutSeconds,
		Retries: &m.Retries, ResendEveryChecks: &m.ResendEveryChecks, UpsideDown: &m.UpsideDown, Tags: &m.Tags,
	}
	res, err := s.UpdateMonitor(ctx, UpdateMonitorRequestObject{MonitorId: m.Id, Body: &in})
	if err != nil {
		return err
	}
	if _, ok := res.(UpdateMonitor200JSONResponse); !ok {
		s.Log.Warn("auto-monitor: not added to group", "container", container, "monitor", m.Id, "response", res)
		return nil
	}
	s.Log.Info("auto-monitor: added to group", "container", container, "monitor", m.Id)
	return nil
}

// autoMonitor creates the monitor through the same path as POST /monitors, with the
// spec defaults filled in (the request validator fills them for API calls).
func (s *Server) autoMonitor(ctx context.Context, name, container string) error {
	in := MonitorInput{
		Name: name, Type: Docker, Docker: &DockerConfig{Containers: []string{container}},
		IntervalSeconds: new(60), TimeoutSeconds: new(10), Retries: new(1), ResendEveryChecks: new(0),
		UpsideDown: new(false), Tags: &[]string{"docker", "auto"},
	}
	res, err := s.CreateMonitor(ctx, CreateMonitorRequestObject{Body: &in})
	if err != nil {
		return err
	}
	if _, ok := res.(CreateMonitor201JSONResponse); !ok {
		s.Log.Warn("auto-monitor: not created", "container", container, "response", res)
		return nil
	}
	s.Log.Info("auto-monitor: created", "container", container)
	return nil
}
