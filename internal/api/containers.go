package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

const (
	maxLogStreams = 100 // container logs, over all requests
	defaultTail   = 200
)

// listTimeout bounds one container list. Docker can accept a connection and never
// answer, and the pages that wait on the list would then never open. A variable so a
// test can shorten it.
var listTimeout = 5 * time.Second

var errDockerOff = Problem{Title: "Docker is not configured", Status: http.StatusServiceUnavailable,
	Detail: new("Set DOCKER_HOST, e.g. tcp://docker-proxy:2375, and restart")}

func dockerError(err error) Problem {
	return Problem{Title: "Docker API error", Status: http.StatusBadGateway, Detail: new(err.Error())}
}

func (s *Server) ListContainers(ctx context.Context, _ ListContainersRequestObject) (ListContainersResponseObject, error) {
	if s.Docker == nil {
		return ListContainers503ApplicationProblemPlusJSONResponse(errDockerOff), nil
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	list, err := s.Docker.List(ctx)
	if err != nil {
		return ListContainers502ApplicationProblemPlusJSONResponse{DockerUnavailableApplicationProblemPlusJSONResponse(dockerError(err))}, nil
	}
	items := make([]Container, 0, len(list))
	for _, c := range list {
		items = append(items, Container{Name: c.Name, Image: c.Image, State: c.State, Status: c.Status, Health: ContainerHealth(c.Health), Project: c.Project()})
	}
	slices.SortFunc(items, func(a, b Container) int { return cmp.Compare(a.Name, b.Name) })
	return ListContainers200JSONResponse{Items: items}, nil
}

// StreamContainerLogs is never reached: NewHandler serves the stream with
// serveContainerLogs, because the strict handler buffers responses.
func (s *Server) StreamContainerLogs(context.Context, StreamContainerLogsRequestObject) (StreamContainerLogsResponseObject, error) {
	return nil, errors.New("container logs are served by serveContainerLogs")
}

// logEvent is one line of a container's log or, when end is set, the end of that log.
type logEvent struct {
	container string
	line      docker.Line
	end       bool
}

// serveContainerLogs streams the logs of one or more containers, merged, as SSE. One
// request carries them all because a browser opens only about six per server. contract
// has already authenticated the request and checked name and tail against the spec.
func (s *Server) serveContainerLogs(w http.ResponseWriter, r *http.Request) {
	if s.Docker == nil {
		writeProblemValue(w, errDockerOff)
		return
	}
	names := r.URL.Query()["name"]
	tail := defaultTail
	if v := r.URL.Query().Get("tail"); v != "" {
		tail, _ = strconv.Atoi(v)
	}
	n := int32(len(names))
	defer s.logStreams.Add(-n)
	if s.logStreams.Add(n) > maxLogStreams {
		writeProblem(w, http.StatusTooManyRequests, "Too many log streams", fmt.Sprintf("At most %d container logs are open at a time", maxLogStreams))
		return
	}
	// Logout, password change and shutdown end the stream through the hub.
	ctx, release := s.Hub.Hold(r.Context(), ownerFrom(r.Context()))
	defer release()

	logs, err := s.openLogs(ctx, names, tail)
	switch {
	case errors.Is(err, docker.ErrNotFound), errors.Is(err, docker.ErrInvalidName):
		writeProblem(w, http.StatusNotFound, "Container not found", "")
		return
	case err != nil:
		writeProblemValue(w, dockerError(err))
		return
	}

	events := make(chan logEvent, 256)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			if logs[i] != nil {
				s.followLogs(ctx, name, logs[i], events)
			}
			select {
			case events <- logEvent{container: name, end: true}:
			case <-ctx.Done():
			}
		})
	}
	go func() { wg.Wait(); close(events) }()

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte(": connected\n\n")); err != nil || rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil || rc.Flush() != nil {
				return
			}
		case e, ok := <-events:
			if !ok {
				_, _ = w.Write([]byte("event: end\ndata: {}\n\n"))
				_ = rc.Flush()
				return
			}
			kind, b := "line", []byte(nil)
			if e.end {
				kind = "ended"
				b, _ = json.Marshal(map[string]string{"container": e.container})
			} else {
				b, _ = json.Marshal(ContainerLogLine{Container: e.container, Time: e.line.Time, Stream: ContainerLogLineStream(e.line.Stream), Text: e.line.Text})
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b); err != nil {
				return
			}
			if len(events) == 0 { // flush once the backlog is written, not per line
				if rc.Flush() != nil {
					return
				}
			}
		}
	}
}

// openLogs opens every container's log at once. A log that cannot be opened is nil; the
// error is set only when none could be.
func (s *Server) openLogs(ctx context.Context, names []string, tail int) ([]*docker.LogStream, error) {
	logs := make([]*docker.LogStream, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() { logs[i], errs[i] = s.Docker.Logs(ctx, name, tail, time.Time{}, true) })
	}
	wg.Wait()
	var last error
	for _, err := range errs {
		if err == nil {
			return logs, nil
		}
		if last == nil || !errors.Is(err, docker.ErrNotFound) { // an outage says more than a 404
			last = err
		}
	}
	return nil, last
}

// followLogs sends the lines of logs, and of the streams that replace it, until ctx ends
// or the container stops. A Docker log stream can end while the container still runs: a
// socket proxy drops requests that are idle too long (haproxy's default is 10 minutes).
// It is then reopened from just after the last line seen.
func (s *Server) followLogs(ctx context.Context, name string, logs *docker.LogStream, out chan<- logEvent) {
	since := time.Now()
	for {
		_ = logs.Each(func(l docker.Line) error {
			if t, err := time.Parse(time.RFC3339Nano, l.Time); err == nil {
				since = t.Add(time.Nanosecond)
			}
			select {
			case out <- logEvent{container: name, line: l}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		_ = logs.Close()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second): // no tight loop if Docker keeps closing at once
		}
		st, err := s.Docker.Inspect(ctx, name)
		if err != nil || st.Status != "running" {
			return
		}
		if logs, err = s.Docker.Logs(ctx, name, 0, since, true); err != nil {
			return
		}
	}
}
