package check

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	hears    func()
}

// Hears sets what to call whenever Docker answers about a container, at that moment: a check
// or a question about several containers may go on for the others. Set it before the first
// check.
func (d *Docker) Hears(f func()) { d.hears = f }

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
	states, silent, heard, msg, err := d.inspect(ctx, cfg.Containers, timeout)
	if err != nil && !errors.Is(err, docker.ErrUnreachable) {
		return Result{Message: msg, Docker: DockerAnswered, DockerHeard: heard, DockerGap: len(silent) > 0}
	}
	failed, last := d.judgeAll(cfg.Containers, states, silent, keep)
	if len(silent) > 0 && len(failed) == 0 {
		silence := DockerSilent
		if len(silent) < len(cfg.Containers) {
			silence = DockerPartly
		}
		name := cfg.Containers[silent[0]]
		return Result{
			Message: fmt.Sprintf("Docker does not answer about %s: %s", name, strings.TrimPrefix(msg, "docker unreachable: ")),
			Docker:  silence, DockerHeard: heard,
		}
	}
	return Result{
		OK: len(failed) == 0, ResponseMs: elapsedMs(start), Docker: DockerAnswered, DockerHeard: heard, DockerGap: len(silent) > 0,
		Message: groupMessage(len(cfg.Containers), failed, last, "running", "down"),
	}
}

// inspect reads the state of every container, nil for one that does not exist. It asks about
// all of them side by side, in the same timeout: one that gets no answer must not hide that
// Docker answers about another, whichever comes first. silent are the positions of those
// without an answer, and heard is when the latest answer came. err is the first error that is
// not silence, or else the first silence, and msg describes it.
func (d *Docker) inspect(ctx context.Context, names []string, timeout time.Duration) (states []*docker.State, silent []int, heard time.Time, msg string, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	states = make([]*docker.State, len(names))
	errs := make([]error, len(names))
	at := make([]time.Time, len(names))
	var wg sync.WaitGroup
	var panicked atomic.Value
	for i, name := range names {
		wg.Go(func() {
			defer func() { // it is the caller that takes a panic, as when it asked itself
				if p := recover(); p != nil {
					panicked.CompareAndSwap(nil, fmt.Sprint(p))
				}
			}()
			st, err := d.Client.Inspect(ctx, name)
			if !errors.Is(err, docker.ErrUnreachable) {
				if at[i] = time.Now(); d.hears != nil {
					d.hears()
				}
			}
			switch {
			case err == nil:
				states[i] = &st
			case !errors.Is(err, docker.ErrNotFound):
				errs[i] = err
			}
		})
	}
	wg.Wait()
	if p := panicked.Load(); p != nil {
		panic(p)
	}
	for i, e := range errs {
		if at[i].After(heard) {
			heard = at[i]
		}
		if errors.Is(e, docker.ErrUnreachable) {
			silent = append(silent, i)
		}
	}
	for _, e := range errs { // an answer that is an error says more than silence
		if e != nil && !errors.Is(e, docker.ErrUnreachable) {
			return states, silent, heard, describe(ctx, e, timeout), e
		}
	}
	if len(silent) > 0 {
		msg, err = describe(ctx, errs[silent[0]], timeout), errs[silent[0]]
	}
	return states, silent, heard, msg, err
}

// judgeAll names the containers that are not as they should be, of those that Docker answered
// about. last is what the last of them says.
func (d *Docker) judgeAll(names []string, states []*docker.State, silent []int, keep bool) (failed []string, last string) {
	group := strings.Join(names, ",")
	for i, st := range states {
		if slices.Contains(silent, i) {
			continue
		}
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
