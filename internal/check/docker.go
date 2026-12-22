package check

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
)

type DockerConfig struct {
	Containers []string `json:"containers"`
}

// Docker checks container state through the Engine API. Client is nil when DOCKER_HOST
// is unset.
type Docker struct {
	Client *docker.Client

	mu       sync.Mutex
	restarts map[string]int // last RestartCount seen, by container list and name
}

// maxListed caps how many failing containers a group's message names.
const maxListed = 5

// Check passes while every container runs and its healthcheck, if it has one, is healthy.
// A restart since the previous check fails once, so a crash loop that is quick enough to
// look "running" at every check still shows. Every container is looked at even after one
// fails, so the message names all that are down.
func (d *Docker) Check(ctx context.Context, cfg DockerConfig, timeout time.Duration) Result {
	if d.Client == nil {
		return Result{Message: "Docker is not configured (set DOCKER_HOST)"}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	group := strings.Join(cfg.Containers, ",")
	var failed []string
	var last string
	for _, name := range cfg.Containers {
		st, err := d.Client.Inspect(ctx, name)
		ok := false
		switch {
		case errors.Is(err, docker.ErrNotFound):
			last = "container not found"
		case err != nil:
			return Result{Message: describe(ctx, err, timeout)}
		default:
			// Keyed by group too: a container may also have a monitor of its own, and
			// each must see the restart.
			ok, last = judge(st, d.restarted(group+"/"+name, st.RestartCount))
		}
		if !ok {
			failed = append(failed, name+": "+last)
		}
	}
	return Result{
		OK: len(failed) == 0, ResponseMs: elapsedMs(start),
		Message: groupMessage(len(cfg.Containers), failed, last, "running", "down"),
	}
}

// groupMessage sums up a check of n containers. One container just shows its own state.
func groupMessage(n int, failed []string, last, good, bad string) string {
	switch {
	case n == 1:
		return last
	case len(failed) == 0:
		return fmt.Sprintf("all %d containers %s", n, good)
	}
	msg := fmt.Sprintf("%d of %d %s: %s", len(failed), n, bad, strings.Join(failed[:min(len(failed), maxListed)], "; "))
	if more := len(failed) - maxListed; more > 0 {
		msg += fmt.Sprintf("; and %d more", more)
	}
	return msg
}

func judge(st docker.State, restarted bool) (ok bool, msg string) {
	switch {
	case st.Status == "exited" || st.Status == "dead":
		return false, fmt.Sprintf("%s with code %d", st.Status, st.ExitCode)
	case st.Status != "running":
		return false, st.Status
	case st.Health == "unhealthy":
		return false, "running but unhealthy"
	case st.Health == "starting":
		return false, "running, health check starting"
	case restarted:
		return false, fmt.Sprintf("restarted since last check (%d restarts)", st.RestartCount)
	case st.Health == "healthy":
		return true, "running (healthy)"
	default:
		return true, "running"
	}
}

func (d *Docker) restarted(key string, count int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.restarts == nil {
		d.restarts = map[string]int{}
	}
	prev, seen := d.restarts[key]
	d.restarts[key] = count
	return seen && count > prev
}
