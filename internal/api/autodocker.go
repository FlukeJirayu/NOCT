package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// OptOutLabel on a container keeps the auto-monitor away from it.
const OptOutLabel = "noct.monitor"

const maxContainers = 50 // DockerConfig.containers maxItems

const (
	minUptime = 10 * time.Minute // a new container runs this long before it gets a monitor
	goneAfter = 10 * time.Minute // a container is missing this long before its monitor goes

	establishedAge = time.Hour      // a monitor older than this is no one-off job's
	goneAfterLong  = 24 * time.Hour // goneAfter for such a monitor: its history outlives maintenance

	pollTimeout = 30 * time.Second // a Docker that accepts but never answers must not stop the loop
)

// WatchContainers creates a docker monitor for each new container and deletes it once the
// container no longer exists. The setting dockerAutoMonitor turns it on and off and is read
// at every poll; while it is off a poll does nothing.
// It polls the container list every interval, which needs only the CONTAINERS permission
// of a socket proxy, unlike the event stream.
//
// Rules:
//   - On the very first run, and on the first one after the setting is turned on, every
//     existing container is recorded as seen and gets nothing, so turning the feature on
//     does not flood the dashboard.
//   - A new container gets a monitor once it has been running for minUptime without a
//     restart, so CI jobs and other one-off containers are skipped.
//   - A name is handled once (store table docker_seen): deleting an auto-created monitor
//     does not bring it back, and a container that already has a monitor is left alone.
//   - A container missing from every list for goneAfter (goneAfterLong once the monitor is
//     older than establishedAge) leaves the monitor the watcher put it in; a monitor with
//     none left is deleted. The name is then forgotten, so a container that comes back
//     later is new again. A stopped container still exists and stays down. Containers
//     a user chose, or kept in a PUT, are never taken out.
//   - The label noct.monitor=false opts a container out.
//   - A new container of a Compose project that already has a group monitor joins it.
//     In the mode "project", the first new container of a project starts such a group.
func (s *Server) WatchContainers(ctx context.Context, interval time.Duration) {
	w := &containerWatch{s: s, timeout: pollTimeout, missing: map[string]time.Time{}}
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
	byProject bool                 // of the poll that runs now
	timeout   time.Duration        // of one poll
	missing   map[string]time.Time // auto_containers not in the list, since when
}

func (w *containerWatch) poll(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	s := w.s
	mode, err := s.autoMonitorMode(ctx)
	if err != nil {
		return err
	}
	if mode == DockerAutoMonitorOff {
		clear(w.missing) // nobody was looking, so the time missing starts over
		return nil
	}
	w.byProject = mode == DockerAutoMonitorProject
	list, err := s.Docker.List(ctx)
	if err != nil {
		clear(w.missing)
		return err
	}
	if err := w.removeGone(ctx, list, now); err != nil {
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
	baseline, err := q.AutoMonitorBaseline(ctx)
	if err != nil {
		return err
	}
	if len(seenList) == 0 || baseline != 0 {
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
		if err := store.New(s.Store.W).ClearAutoMonitorBaseline(ctx); err != nil {
			return err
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

// removeGone takes containers that have been missing for goneAfter, or goneAfterLong in an
// established monitor, out of the monitors the watcher put them in, and deletes the
// monitors that have none left. list is a successful Docker list.
func (w *containerWatch) removeGone(ctx context.Context, list []docker.Container, now time.Time) error {
	rows, err := store.New(w.s.Store.R).ListMonitors(ctx)
	if err != nil {
		return err
	}
	exists := make(map[string]bool, len(list))
	for _, c := range list {
		exists[c.Name] = true
		delete(w.missing, c.Name)
	}
	for _, r := range rows {
		auto := autoContainers(r)
		if len(auto) == 0 {
			continue
		}
		cfg, err := check.Decode(r.Type, r.Config)
		if err != nil {
			continue
		}
		wait := goneAfter
		if now.Sub(time.UnixMilli(r.CreatedAt)) > establishedAge {
			wait = goneAfterLong
		}
		var keep, gone []string
		for _, name := range cfg.Docker.Containers {
			own := exists[name] || !slices.Contains(auto, name)
			if _, ok := w.missing[name]; !ok && !own {
				w.missing[name] = now
			}
			if own || now.Sub(w.missing[name]) < wait {
				keep = append(keep, name)
				continue
			}
			// Deleting cannot be undone, so ask for the container by name too: the list
			// shows only one name of a container that has several (docker run --link).
			_, err := w.s.Docker.Inspect(ctx, name)
			switch {
			case err == nil:
				keep = append(keep, name)
			case errors.Is(err, docker.ErrNotFound):
				gone = append(gone, name)
			default:
				return err
			}
		}
		if len(gone) > 0 {
			if err := w.s.dropContainers(ctx, r, keep, gone); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropContainers leaves the monitor old with the containers in keep, or deletes it
// when there are none.
func (s *Server) dropContainers(ctx context.Context, old store.Monitor, keep, gone []string) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	row, err := store.New(s.Store.R).GetMonitor(ctx, old.ID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.UpdatedAt != old.UpdatedAt {
		return nil // the user deleted or edited it just now
	}
	if err != nil {
		return err
	}
	// Before the monitor changes, so that a failure in between is retried next poll.
	for _, name := range gone {
		if err := store.New(s.Store.W).DeleteDockerSeen(ctx, name); err != nil {
			return err
		}
	}
	if len(keep) > 0 {
		if err := s.setContainers(ctx, row, keep, slices.DeleteFunc(autoContainers(row), func(n string) bool { return slices.Contains(gone, n) })); err != nil {
			return err
		}
		s.Log.Info("auto-monitor: removed from group, container gone", "containers", gone, "monitor", row.ID)
		return nil
	}
	if _, err := s.DeleteMonitor(ctx, DeleteMonitorRequestObject{MonitorId: row.ID}); err != nil {
		return err
	}
	s.Log.Info("auto-monitor: deleted, container gone", "containers", gone, "monitor", row.ID)
	return nil
}

// add puts a new container under a monitor: none if it already has one, its project's
// group if there is one, or a monitor of its own. project maps the names of all current
// containers to their Compose project.
func (w *containerWatch) add(ctx context.Context, name string, project map[string]string) error {
	w.s.editMu.Lock()
	defer w.s.editMu.Unlock()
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

// autoContainers are the containers the auto-monitor put into the monitor.
func autoContainers(row store.Monitor) []string {
	var names []string
	if row.AutoContainers != nil {
		_ = json.Unmarshal([]byte(*row.AutoContainers), &names) // unreadable: treat all as the user's
	}
	return names
}

func autoJSON(names []string) *string {
	if len(names) == 0 {
		return nil
	}
	b, _ := json.Marshal(names)
	s := string(b)
	return &s
}

// joinGroup adds a container to a group monitor. Call with editMu held and row read under
// it, so that it cannot undo a user's edit.
func (s *Server) joinGroup(ctx context.Context, row store.Monitor, container string) error {
	cfg, err := check.Decode(row.Type, row.Config)
	if err != nil {
		return err
	}
	if err := s.setContainers(ctx, row, append(cfg.Docker.Containers, container), append(autoContainers(row), container)); err != nil {
		return err
	}
	s.Log.Info("auto-monitor: added to group", "container", container, "monitor", row.ID)
	return nil
}

// setContainers changes the containers of a docker monitor through the same path as PUT.
// auto is its new auto_containers. Call with editMu held.
func (s *Server) setContainers(ctx context.Context, row store.Monitor, containers, auto []string) error {
	m, err := s.toMonitor(ctx, row)
	if err != nil {
		return err
	}
	in := MonitorInput{
		Name: m.Name, Type: m.Type, Docker: &DockerConfig{Containers: containers},
		IntervalSeconds: &m.IntervalSeconds, RetryIntervalSeconds: m.RetryIntervalSeconds, TimeoutSeconds: &m.TimeoutSeconds,
		Retries: &m.Retries, ResendEveryChecks: &m.ResendEveryChecks, UpsideDown: &m.UpsideDown, Tags: &m.Tags,
	}
	res, err := s.updateMonitor(ctx, UpdateMonitorRequestObject{MonitorId: m.Id, Body: &in}, auto)
	if err != nil {
		return err
	}
	if _, ok := res.(UpdateMonitor200JSONResponse); !ok {
		return fmt.Errorf("monitor %d not updated: %+v", m.Id, res)
	}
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
	res, err := s.createMonitor(ctx, CreateMonitorRequestObject{Body: &in}, createOptions{auto: []string{container}})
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
