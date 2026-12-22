package api

import (
	"context"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// OptOutLabel on a container keeps the auto-monitor away from it.
const OptOutLabel = "noct.monitor"

// WatchContainers creates a docker monitor for each new container (DOCKER_AUTO_MONITOR).
// It polls the container list every interval, which needs only the CONTAINERS permission
// of a socket proxy, unlike the event stream.
//
// Rules:
//   - On the very first run every existing container is recorded as seen and gets
//     nothing, so turning the feature on does not flood the dashboard.
//   - A new container gets a monitor once it has been running at two polls in a row,
//     so one-off `docker run --rm` jobs are skipped.
//   - A name is handled once (store table docker_seen): deleting an auto-created monitor
//     does not bring it back, and a container that already has a monitor is left alone.
//   - The label noct.monitor=false opts a container out.
func (s *Server) WatchContainers(ctx context.Context, interval time.Duration) {
	w := &containerWatch{s: s, pending: map[string]bool{}}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := w.poll(ctx); err != nil && ctx.Err() == nil {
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
	s       *Server
	pending map[string]bool // new and running at the previous poll
}

func (w *containerWatch) poll(ctx context.Context) error {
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
	now := time.Now().UnixMilli()
	mark := func(name string) error {
		return store.New(s.Store.W).AddDockerSeen(ctx, store.AddDockerSeenParams{Name: name, SeenAt: now})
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
	watched, err := s.watchedContainers(ctx)
	if err != nil {
		return err
	}

	pending := map[string]bool{}
	for _, c := range list {
		if seen[c.Name] || c.State != "running" || c.Labels[OptOutLabel] == "false" {
			continue
		}
		if !w.pending[c.Name] {
			pending[c.Name] = true // check again next poll
			continue
		}
		if !watched[c.Name] {
			if err := s.autoMonitor(ctx, c.Name); err != nil {
				return err
			}
		}
		if err := mark(c.Name); err != nil {
			return err
		}
	}
	w.pending = pending
	return nil
}

// watchedContainers is the set of container names some docker monitor already checks.
func (s *Server) watchedContainers(ctx context.Context) (map[string]bool, error) {
	rows, err := store.New(s.Store.R).ListMonitors(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		if r.Type != string(Docker) {
			continue
		}
		if c, err := check.Decode(r.Type, r.Config); err == nil {
			out[c.Docker.Container] = true
		}
	}
	return out, nil
}

// autoMonitor creates the monitor through the same path as POST /monitors, with the
// spec defaults filled in (the request validator fills them for API calls).
func (s *Server) autoMonitor(ctx context.Context, name string) error {
	in := MonitorInput{
		Name: name, Type: Docker, Docker: &DockerConfig{Container: name},
		IntervalSeconds: new(60), TimeoutSeconds: new(10), Retries: new(1), ResendEveryChecks: new(0),
		UpsideDown: new(false), Tags: &[]string{"docker", "auto"},
	}
	res, err := s.CreateMonitor(ctx, CreateMonitorRequestObject{Body: &in})
	if err != nil {
		return err
	}
	if _, ok := res.(CreateMonitor201JSONResponse); !ok {
		s.Log.Warn("auto-monitor: not created", "container", name, "response", res)
		return nil
	}
	s.Log.Info("auto-monitor: created", "container", name)
	return nil
}
