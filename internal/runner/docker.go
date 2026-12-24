package runner

import (
	"context"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/check"
	"github.com/FlukeJirayu/NOCT/internal/maintenance"
	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// loadDocker picks up an outage that was open when Noct stopped.
func (r *Runner) loadDocker(ctx context.Context) error {
	if r.DockerAnswers == nil { // nobody will see Docker come back
		_, err := r.st.EndDockerOutage(ctx)
		return err
	}
	since, err := store.New(r.st.R).DockerOutageSince(ctx)
	if err != nil || since == 0 {
		return err
	}
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	r.docker.open, r.docker.since = true, time.UnixMilli(since)
	r.askDocker()
	return nil
}

// endIdleOutage drops an open outage, without an alert, when no docker monitor but id is
// active: nobody would see it end, and it would hide the next one.
func endIdleOutage(ctx context.Context, q *store.Queries, id int64) (idle bool, err error) {
	n, err := q.CountActiveDockerMonitors(ctx, id)
	if err != nil || n > 0 {
		return false, err
	}
	_, err = q.EndDockerOutage(ctx)
	return err == nil, err
}

func (r *Runner) resetDocker() {
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	r.docker = dockerWatch{}
}

// addDocker tells the watch about an active docker monitor, before its first check.
func (r *Runner) addDocker(l *live) {
	if l.docker {
		r.dockerMu.Lock()
		defer r.dockerMu.Unlock()
		r.docker.look(l.row.ID).quiet = l.inWindow || maintenance.Active(r.Windows(), l.row.ID, l.tags, time.Now())
	}
}

func (r *Runner) forgetDocker(id int64) {
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	r.docker.forget(id)
}

// recordDocker takes a check that asked Docker. An answer is judged like any other result. A
// check without one says nothing about the containers: the monitor keeps its status and
// counters, and the beat counts as neither up nor down. Only when the watch says that Docker
// answers about others does the monitor alert, once. In a maintenance window it is a failure that
// is expected, as for any monitor. Call with l.mu held, after sync.
func (r *Runner) recordDocker(l *live, at time.Time, res check.Result) time.Duration {
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	r.docker.covered(l.row.ID, l.inWindow)
	var next time.Duration
	if res.Docker == check.DockerAnswered {
		r.tellDocker(r.docker.answered(l.row.ID, time.Now()))
		next = r.record(l, at, res, false)
	} else {
		_, r.dockerReason, _ = strings.Cut(res.Message, ": ")
		news, alone := r.docker.missed(l.row.ID, res.Docker == check.DockerPartly, time.Now())
		if l.inWindow || alone && l.state.Status != monitor.Down { // a monitor that is down had its alert
			next = r.record(l, at, check.Result{OK: l.row.UpsideDown != 0, Message: res.Message}, true)
		} else {
			l.state.Failed = true // so that a window that starts now shows maintenance, as after a restart
			next = l.retryAware()
			r.w.Add(stats.Beat{
				MonitorID: l.row.ID, Time: at, Status: monitor.Unknown, Message: res.Message,
				Retries: l.state.Retries, DownCount: l.state.DownCount,
			})
		}
		r.tellDocker(news)
		r.askDocker()
	}
	if r.dockerAsking { // replace a recheck that was asked for as this check began, or it counts twice
		r.schedule(l.row.ID, next)
	}
	return next
}

// tellDocker queues the alerts for news. The writer knows which channels were told already.
// Call with dockerMu held.
func (r *Runner) tellDocker(news dockerNews) {
	if news != (dockerNews{}) {
		r.w.Add(stats.Beat{
			Time: time.Now(), Message: r.dockerReason, DockerDownSince: news.down, DockerListed: news.listed,
			DockerMonitors: r.docker.affected(), DockerUpSince: news.up,
		})
	}
}

// askDocker asks Docker every dockerAsk whether it answers, until there is no need to, so that
// the end of an outage does not depend on the intervals of the monitors. Call with dockerMu held.
func (r *Runner) askDocker() {
	if r.dockerAsking {
		return
	}
	r.dockerAsking = true
	r.dockerDone.Go(func() {
		tick := time.NewTicker(dockerAsk)
		defer tick.Stop()
		for idle := false; !idle; {
			select {
			case <-r.ctx.Done():
				return
			case <-tick.C:
			}
			ok := r.DockerAnswers(r.ctx)
			if r.ctx.Err() != nil {
				return
			}
			idle = r.dockerAsked(ok)
		}
	})
}

func (r *Runner) dockerAsked(ok bool) (idle bool) {
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	news, recheck, idle := r.docker.asked(ok, time.Now())
	r.tellDocker(news)
	for _, id := range recheck { // with the lock held, so stop cannot come in between
		r.schedule(id, 0)
	}
	if idle {
		r.dockerAsking = false
	}
	return idle
}
