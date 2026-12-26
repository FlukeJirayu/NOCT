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
	if r.Docker == nil { // nobody will see Docker come back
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

// addDocker tells the watch about an active docker monitor, before its first check. Call with
// l.mu held.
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
	if res.Docker == check.DockerAnswered {
		news, _ := r.docker.answered(l.row.ID, heardAt(res), time.Now(), res.DockerGap, false)
		next := r.record(l, at, res, false)
		r.tellDocker(news) // after the beat of the check that it follows from
		return next
	}
	_, r.dockerReason, _ = strings.Cut(res.Message, ": ")
	news, alone := r.docker.missed(l.row.ID, res.Docker == check.DockerPartly, time.Now(), false)
	var next time.Duration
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
	return next
}

// askMonitor asks Docker about the containers of a monitor, for the watch, and tells it what
// came of it (R7). It is no check: it takes no worker, and an answer changes nothing of the
// monitor. Two things can follow from it. If Docker answers and the latest check of the monitor
// had no answer, the monitor is checked now. And if this is the time without an answer after
// which the monitor alerts alone, it does (R3): no further check is made for that, which could
// use up a retry before the interval allows.
func (r *Runner) askMonitor(a asking) {
	l := r.get(a.id)
	if l == nil {
		return
	}
	l.mu.Lock()
	cfg, timeout, gen := l.cfg, time.Duration(l.row.TimeoutS)*time.Second, l.gen
	l.mu.Unlock()
	if cfg.Docker == nil {
		return
	}
	at := time.Now()
	res, ok := func() (res check.Result, ok bool) {
		defer func() { // a question is no reason to end Noct
			if p := recover(); p != nil {
				r.log.Error("docker question", "monitor", a.id, "panic", p)
			}
		}()
		return r.Docker.Asks(r.ctx, *cfg.Docker, timeout), true
	}()
	if !ok {
		r.dockerMu.Lock()
		r.docker.told(a)
		r.dockerMu.Unlock()
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if r.ctx.Err() != nil || r.get(a.id) != l {
		return
	}
	r.sync(l)
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	// A window that began or ended meanwhile: as for a check, the result is not used.
	if !r.docker.told(a) || l.gen != gen {
		return
	}
	// The writer drops this beat. It goes through it so that who watches the writer sees the
	// questions in order with the checks and the news.
	asked := stats.Beat{MonitorID: a.id, Time: at, Probe: true}
	var news dockerNews
	var now, alone bool
	if res.Docker == check.DockerAnswered {
		news, now = r.docker.answered(a.id, heardAt(res), time.Now(), res.DockerGap, true)
	} else {
		_, r.dockerReason, _ = strings.Cut(res.Message, ": ")
		news, alone = r.docker.missed(a.id, res.Docker == check.DockerPartly, time.Now(), true)
		defer r.askDocker()
	}
	r.w.Add(asked)
	if alone && !l.inWindow && l.state.Status != monitor.Down { // a monitor that is down had its alert
		r.record(l, at, check.Result{OK: l.row.UpsideDown != 0, Message: res.Message}, true)
	}
	r.tellDocker(news)
	if now && !l.catchUp {
		l.catchUp = true
		r.schedule(a.id, 0) // with the locks held, so stop cannot come in between
	}
}

// heardAt is when the answer of res came.
func heardAt(res check.Result) time.Time {
	if res.DockerHeard.IsZero() {
		return time.Now()
	}
	return res.DockerHeard
}

// dockerHeard takes that Docker answered about a container just now (R2), whatever becomes of
// the check or the question that asked: it may go on for other containers of the monitor, or
// its result may not be used, because the monitor changed or another answer came first.
func (r *Runner) dockerHeard() {
	if r.ctx.Err() != nil {
		return
	}
	r.dockerMu.Lock()
	defer r.dockerMu.Unlock()
	r.tellDocker(r.docker.any(time.Now()))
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

// askDocker asks Docker every dockerAsk whether it answers, and about the containers that the
// watch names, until there is no need to, so that neither the start nor the end of an outage
// depends on the intervals of the monitors. Call with dockerMu held.
func (r *Runner) askDocker() {
	if r.dockerAsking || r.Docker == nil {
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
			ok := func() (ok bool) {
				defer func() { // as for a question about containers: no reason to end Noct
					if p := recover(); p != nil {
						r.log.Error("docker question", "panic", p)
					}
				}()
				return r.Docker.Answers(r.ctx)
			}()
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
	news, ask, idle := r.docker.asked(ok, time.Now())
	r.tellDocker(news)
	for _, a := range ask {
		r.dockerDone.Go(func() { r.askMonitor(a) })
	}
	if idle {
		r.dockerAsking = false
	}
	return idle
}
