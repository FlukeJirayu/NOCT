package check

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

type DockerConfig struct {
	Container string `json:"container"`
}

// Docker checks a container's state through the Engine API. Client is nil when
// DOCKER_HOST is unset.
type Docker struct {
	Client *docker.Client

	mu       sync.Mutex
	restarts map[string]int // last RestartCount seen per container name
}

// Check passes while the container runs and its healthcheck, if it has one, is healthy.
// A restart since the previous check fails once, so a crash loop that is quick enough to
// look "running" at every check still shows.
func (d *Docker) Check(ctx context.Context, cfg DockerConfig, timeout time.Duration) Result {
	if d.Client == nil {
		return Result{Message: "Docker is not configured (set DOCKER_HOST)"}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	st, err := d.Client.Inspect(ctx, cfg.Container)
	ms := elapsedMs(start)
	switch {
	case errors.Is(err, docker.ErrNotFound):
		return Result{ResponseMs: ms, Message: "container not found"}
	case err != nil:
		return Result{Message: describe(ctx, err, timeout)}
	}
	restarted := d.restarted(cfg.Container, st.RestartCount)
	switch {
	case st.Status != "running":
		if st.Status == "exited" || st.Status == "dead" {
			return Result{ResponseMs: ms, Message: fmt.Sprintf("%s with code %d", st.Status, st.ExitCode)}
		}
		return Result{ResponseMs: ms, Message: st.Status}
	case st.Health == "unhealthy":
		return Result{ResponseMs: ms, Message: "running but unhealthy"}
	case st.Health == "starting":
		return Result{ResponseMs: ms, Message: "running, health check starting"}
	case restarted:
		return Result{ResponseMs: ms, Message: fmt.Sprintf("restarted since last check (%d restarts)", st.RestartCount)}
	case st.Health == "healthy":
		return Result{OK: true, ResponseMs: ms, Message: "running (healthy)"}
	default:
		return Result{OK: true, ResponseMs: ms, Message: "running"}
	}
}

func (d *Docker) restarted(name string, count int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.restarts == nil {
		d.restarts = map[string]int{}
	}
	prev, seen := d.restarts[name]
	d.restarts[name] = count
	return seen && count > prev
}
