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
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

const (
	maxLogStreams = 10
	defaultTail   = 200
)

var errDockerOff = Problem{Title: "Docker is not configured", Status: http.StatusServiceUnavailable,
	Detail: new("Set DOCKER_HOST, e.g. tcp://docker-proxy:2375, and restart")}

func dockerError(err error) Problem {
	return Problem{Title: "Docker API error", Status: http.StatusBadGateway, Detail: new(err.Error())}
}

func (s *Server) ListContainers(ctx context.Context, _ ListContainersRequestObject) (ListContainersResponseObject, error) {
	if s.Docker == nil {
		return ListContainers503ApplicationProblemPlusJSONResponse(errDockerOff), nil
	}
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

// serveContainerLogs streams one container's log as SSE. contract has already
// authenticated the request and checked name and tail against the spec.
func (s *Server) serveContainerLogs(w http.ResponseWriter, r *http.Request) {
	if s.Docker == nil {
		writeProblemValue(w, errDockerOff)
		return
	}
	name := r.PathValue("name")
	tail := defaultTail
	if v := r.URL.Query().Get("tail"); v != "" {
		tail, _ = strconv.Atoi(v)
	}
	if s.logStreams.Add(1) > maxLogStreams {
		s.logStreams.Add(-1)
		writeProblem(w, http.StatusTooManyRequests, "Too many log streams", fmt.Sprintf("At most %d are open at a time", maxLogStreams))
		return
	}
	defer s.logStreams.Add(-1)
	// Logout, password change and shutdown end the stream through the hub.
	ctx, release := s.Hub.Hold(r.Context(), ownerFrom(r.Context()))
	defer release()

	logs, err := s.Docker.Logs(ctx, name, tail, time.Time{}, true)
	switch {
	case errors.Is(err, docker.ErrNotFound), errors.Is(err, docker.ErrInvalidName):
		writeProblem(w, http.StatusNotFound, "Container not found", "")
		return
	case err != nil:
		writeProblemValue(w, dockerError(err))
		return
	}

	lines := make(chan docker.Line, 256)
	go func() {
		defer close(lines)
		s.followLogs(ctx, name, logs, lines)
	}()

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
		case l, ok := <-lines:
			if !ok {
				_, _ = w.Write([]byte("event: end\ndata: {}\n\n"))
				_ = rc.Flush()
				return
			}
			b, _ := json.Marshal(ContainerLogLine{Time: l.Time, Stream: ContainerLogLineStream(l.Stream), Text: l.Text})
			if _, err := fmt.Fprintf(w, "event: line\ndata: %s\n\n", b); err != nil {
				return
			}
			if len(lines) == 0 { // flush once the backlog is written, not per line
				if rc.Flush() != nil {
					return
				}
			}
		}
	}
}

// followLogs sends the lines of logs, and of the streams that replace it, until ctx ends
// or the container stops. A Docker log stream can end while the container still runs: a
// socket proxy drops requests that are idle too long (haproxy's default is 10 minutes).
// It is then reopened from just after the last line seen.
func (s *Server) followLogs(ctx context.Context, name string, logs *docker.LogStream, out chan<- docker.Line) {
	since := time.Now()
	for {
		_ = logs.Each(func(l docker.Line) error {
			if t, err := time.Parse(time.RFC3339Nano, l.Time); err == nil {
				since = t.Add(time.Nanosecond)
			}
			select {
			case out <- l:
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
