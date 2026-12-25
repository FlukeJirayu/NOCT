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

// DockerAPI is whether Docker answered a check, whatever it said about the containers. It is
// zero when the check did not ask Docker.
//
// No answer is never evidence about a container: such a result is neither up nor down, and what
// it means is for the runner to decide, which sees all checks.
type DockerAPI int

const (
	DockerAnswered DockerAPI = iota + 1
	DockerSilent             // no answer, see docker.ErrUnreachable
	DockerPartly             // no answer about one container of the group, after answers about others
)

// maxListed caps how many failing containers a group's message names.
const maxListed = 5

// answerTimeout is how long Docker may take to answer whether it is there. A check has the
// timeout of its monitor instead, always.
const answerTimeout = 5 * time.Second

// Check passes while every container runs and its healthcheck, if it has one, is healthy.
// A restart since the previous check fails once, so a crash loop that is quick enough to
// look "running" at every check still shows. Every container is looked at even after one
// fails, so the message names all that are down.
func (d *Docker) Check(ctx context.Context, cfg DockerConfig, timeout time.Duration) Result {
	return d.look(ctx, cfg, timeout, true)
}

// Asks reports whether Docker answers about the containers of cfg, as a Check at this moment
// would find. It changes nothing: the restart that the next Check should report is still news
// to it. So whoever only wants to know whether Docker is there can ask as often as it likes.
func (d *Docker) Asks(ctx context.Context, cfg DockerConfig, timeout time.Duration) Result {
	return d.look(ctx, cfg, timeout, false)
}

// look is Check. Unless keep is set, it does not remember the restart counts that it saw.
func (d *Docker) look(ctx context.Context, cfg DockerConfig, timeout time.Duration, keep bool) Result {
	if d.Client == nil {
		return Result{Message: "Docker is not configured (set DOCKER_HOST)"}
	}
	start := time.Now()
	states, msg, err := d.inspect(ctx, cfg.Containers, timeout)
	failed, last := d.judgeAll(cfg.Containers, states, keep)
	switch {
	case errors.Is(err, docker.ErrUnreachable) && len(failed) == 0:
		silence := DockerSilent
		if len(states) > 0 {
			silence = DockerPartly
		}
		name := cfg.Containers[len(states)]
		return Result{Message: fmt.Sprintf("Docker does not answer about %s: %s", name, strings.TrimPrefix(msg, "docker unreachable: ")), Docker: silence}
	case err != nil && !errors.Is(err, docker.ErrUnreachable):
		return Result{Message: msg, Docker: DockerAnswered}
	}
	return Result{
		OK: len(failed) == 0, ResponseMs: elapsedMs(start), Docker: DockerAnswered,
		Message: groupMessage(len(cfg.Containers), failed, last, "running", "down"),
	}
}

// inspect reads the state of every container, nil for one that does not exist. It stops at
// any other error, which msg describes, and then returns the states it did read.
func (d *Docker) inspect(ctx context.Context, names []string, timeout time.Duration) (states []*docker.State, msg string, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for _, name := range names {
		st, err := d.Client.Inspect(ctx, name)
		switch {
		case err == nil:
			states = append(states, &st)
		case errors.Is(err, docker.ErrNotFound):
			states = append(states, nil)
		default:
			return states, describe(ctx, err, timeout), err
		}
	}
	return states, "", nil
}

// judgeAll names the containers that are not as they should be. states may be shorter than
// names. last is what the last container says.
func (d *Docker) judgeAll(names []string, states []*docker.State, keep bool) (failed []string, last string) {
	group := strings.Join(names, ",")
	for i, st := range states {
		ok := false
		if st == nil {
			last = "container not found"
		} else {
			// Keyed by group too: a container may also have a monitor of its own, and
			// each must see the restart.
			ok, last = judge(*st, d.restarted(group+"/"+names[i], st.RestartCount, keep))
		}
		if !ok {
			failed = append(failed, names[i]+": "+last)
		}
	}
	return failed, last
}

// Answers asks Docker for the container list and reports whether it answers.
func (d *Docker) Answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	return d.Client.Answers(ctx)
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

// restarted reports whether count is more than at the latest call that kept it.
func (d *Docker) restarted(key string, count int, keep bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.restarts == nil {
		d.restarts = map[string]int{}
	}
	prev, seen := d.restarts[key]
	if keep {
		d.restarts[key] = count
	}
	return seen && count > prev
}
