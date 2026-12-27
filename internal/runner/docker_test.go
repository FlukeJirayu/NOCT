package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// fakeDocker answers for containers by name: a state such as "running", an HTTP status for an
// error on that container alone, or "flaky" for an error every other time. Unlisted names do
// not exist.
type fakeDocker struct {
	mu         sync.Mutex
	down       bool // every call gets a 502
	hang       bool // every call waits until the caller gives up
	list       int  // HTTP status of the container list, 0 for 200
	calls      int  // to flaky containers
	asked      int  // how often the list was asked for
	inspects   map[string]int
	containers map[string]string

	deaf                    bool // every inspect waits until the caller gives up
	inspectTakes, listTakes time.Duration
}

func (f *fakeDocker) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	hang, takes := f.hang || f.deaf && r.URL.Path != "/containers/json", f.inspectTakes
	if r.URL.Path == "/containers/json" {
		takes = f.listTakes
	}
	code, body := f.answer(r.URL.Path)
	f.mu.Unlock()
	if hang {
		takes = time.Hour
	}
	select {
	case <-time.After(takes):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (f *fakeDocker) answer(path string) (code int, body string) {
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/json")
	state, ok := f.containers[name]
	if f.inspects == nil {
		f.inspects = map[string]int{}
	}
	f.inspects[name]++
	if state == "flaky" {
		if f.calls++; f.calls%2 == 0 {
			return 500, ""
		}
		state = "running"
	}
	if path == "/containers/json" {
		f.asked++
	}
	failure, _ := strconv.Atoi(state)
	switch {
	case f.down:
		return 502, ""
	case path == "/containers/json":
		return cmp.Or(f.list, 200), "[]"
	case !ok:
		return 404, ""
	case failure > 0:
		return failure, ""
	}
	return 200, fmt.Sprintf(`{"Name":"/%s","State":{"Status":%q,"ExitCode":1}}`, name, state)
}

func (f *fakeDocker) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

// inspected is how often Docker was asked about a container.
func (f *fakeDocker) inspected(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inspects[name]
}

// dockerRig is a runner on a fake Docker. Alerts stay in notify_jobs, where they can be counted.
type dockerRig struct {
	t    *testing.T
	path string
	dc   *docker.Client
	fake *fakeDocker
	st   *store.Store
	r    *Runner
	stop func()
	seen func([]stats.Beat) // gets every beat that was written
	via  *swapTransport
}

// swapTransport lets a test replace the fake Docker while checks are on their way.
type swapTransport struct {
	mu sync.Mutex
	rt http.RoundTripper
}

func (s *swapTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	rt := s.rt
	s.mu.Unlock()
	return rt.RoundTrip(r)
}

// transport makes rt the Docker that the runner talks to from now on.
func (d *dockerRig) transport(rt http.RoundTripper) {
	if d.via == nil {
		d.via = &swapTransport{rt: rt}
		d.dc.SetTransport(d.via)
		return
	}
	d.via.mu.Lock()
	d.via.rt = rt
	d.via.mu.Unlock()
}

// inParallel marks t parallel once: a test may come here several times, from a loop.
var inParallel sync.Map

// parallel lets t run beside the other tests. Each has its own database, Docker and clock.
func parallel(t *testing.T) {
	t.Helper()
	if _, again := inParallel.LoadOrStore(t, true); !again {
		t.Cleanup(func() { inParallel.Delete(t) })
		t.Parallel()
	}
}

// dockerTest runs fn on a fake clock, in parallel with the other tests.
func dockerTest(t *testing.T, containers map[string]string, fn func(d *dockerRig)) {
	t.Helper()
	parallel(t)
	path := filepath.Join(t.TempDir(), "t.db")
	synctest.Test(t, func(t *testing.T) {
		dc, err := docker.New("tcp://docker")
		if err != nil {
			t.Fatal(err)
		}
		d := &dockerRig{t: t, path: path, dc: dc, fake: &fakeDocker{containers: containers}}
		d.transport(d.fake)
		d.start()
		fn(d)
	})
}

func (d *dockerRig) start() { d.st, d.r, _, d.stop = bootDocker(d.t, d.path, d.dc, d.seen) }

func (d *dockerRig) channel() int64 {
	d.t.Helper()
	n, err := d.st.CreateNotification(context.Background(), store.CreateNotificationParams{Name: "c", Type: "webhook", Config: "{}"})
	if err != nil {
		d.t.Fatal(err)
	}
	return n.ID
}

func (d *dockerRig) monitor(p store.CreateMonitorParams, channels ...int64) store.Monitor {
	d.t.Helper()
	return d.monitorEvery(time.Minute, p, channels...)
}

func (d *dockerRig) monitorEvery(every time.Duration, p store.CreateMonitorParams, channels ...int64) store.Monitor {
	d.t.Helper()
	ctx := context.Background()
	p.IntervalS, p.TimeoutS, p.Status, p.Tags = int64(every/time.Second), cmp.Or(p.TimeoutS, 10), "pending", "[]"
	if p.Type == "" {
		p.Type, p.Config = "docker", fmt.Sprintf(`{"containers":[%q]}`, p.Name)
	}
	row, err := d.st.CreateMonitor(ctx, p)
	if err != nil {
		d.t.Fatal(err)
	}
	for _, c := range channels {
		if err := d.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: c}); err != nil {
			d.t.Fatal(err)
		}
	}
	if err := d.r.Added(row); err != nil {
		d.t.Fatal(err)
	}
	return row
}

func (d *dockerRig) docker(down bool, for_ time.Duration) {
	d.fake.set(func() { d.fake.down = down })
	time.Sleep(for_)
}

func (d *dockerRig) alerts(channel int64) (names []string, events []notify.Event) {
	d.t.Helper()
	rows, err := d.st.R.Query("SELECT payload FROM notify_jobs WHERE notification_id = ? ORDER BY id", channel)
	if err != nil {
		d.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		var e notify.Event
		if err := rows.Scan(&raw); err != nil {
			d.t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			d.t.Fatal(err)
		}
		names, events = append(names, e.Event+" "+e.Monitor.Name), append(events, e)
	}
	if err := rows.Err(); err != nil {
		d.t.Fatal(err)
	}
	return names, events
}

func (d *dockerRig) expect(what string, channel int64, want ...string) {
	d.t.Helper()
	if got, _ := d.alerts(channel); !slices.Equal(got, want) {
		d.t.Errorf("%s: channel %d got %q, want %q", what, channel, got, want)
	}
}

func (d *dockerRig) count(query string, args ...any) (n int) {
	d.t.Helper()
	if err := d.st.R.QueryRow(query, args...).Scan(&n); err != nil {
		d.t.Fatal(err)
	}
	return n
}

const (
	lost = "docker.unreachable Docker"
	back = "docker.reachable Docker"
)

// tally counts the alerts of a channel by event and monitor.
func (d *dockerRig) tally(channel int64) map[string]int {
	d.t.Helper()
	n := map[string]int{}
	names, _ := d.alerts(channel)
	for _, name := range names {
		n[name]++
	}
	return n
}

// after says how long after t the first alert with this name came, or a day if there is none.
func (d *dockerRig) after(t time.Time, channel int64, name string) time.Duration {
	d.t.Helper()
	names, events := d.alerts(channel)
	for i := range names {
		if names[i] == name && !events[i].Time.Before(t) {
			return events[i].Time.Sub(t)
		}
	}
	return 24 * time.Hour
}

func running(n int) map[string]string {
	c := map[string]string{}
	for i := range n {
		c[fmt.Sprintf("c%02d", i)] = "running"
	}
	return c
}

// spread adds n monitors c00, c01 ... whose checks are spread over a minute.
func (d *dockerRig) spread(n int, retries, channel int64) {
	d.t.Helper()
	for i := range n {
		d.monitor(store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i), Retries: retries}, channel)
		time.Sleep(time.Minute / time.Duration(n))
	}
	time.Sleep(700 * time.Millisecond)
}

func TestDockerOutageIsOneAlert(t *testing.T) {
	containers := map[string]string{}
	for i := range 10 {
		containers[fmt.Sprintf("c%d", i)] = "running"
	}
	containers["idle"] = "running"
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer web.Close()
	dockerTest(t, containers, func(d *dockerRig) {
		ch1, ch2, other, unused := d.channel(), d.channel(), d.channel(), d.channel()
		for i := range 10 {
			links := map[int][]int64{0: {ch1}, 1: {ch2}, 2: {ch1, ch2}}[i]
			if links == nil {
				links = []int64{ch1}
			}
			d.monitor(store.CreateMonitorParams{Name: fmt.Sprintf("c%d", i), Retries: 1, ResendEvery: 2}, links...)
		}
		idle := d.monitor(store.CreateMonitorParams{Name: "idle"}, unused)
		time.Sleep(30 * time.Second) // so nothing below happens at the same instant as a check
		if err := d.r.Pause(context.Background(), idle.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Minute)
		d.expect("all running", ch1)

		d.docker(true, 20*time.Second)
		d.docker(false, 3*time.Minute)
		d.expect("short blip", ch1)
		d.expect("short blip", ch2)

		d.monitor(store.CreateMonitorParams{Name: "web", Type: "http", Config: fmt.Sprintf(`{"url":%q}`, web.URL)}, other)
		d.docker(true, 10*time.Minute)
		d.expect("outage", ch1, lost)
		d.expect("outage", ch2, lost)
		d.expect("outage", other, "monitor.down web")
		if _, e := d.alerts(ch1); !strings.Contains(e[0].Message, " 10 ") || !strings.Contains(e[0].Message, "HTTP 502") || e[0].Status != "down" {
			t.Errorf("outage alert = %+v, want 10 monitors, the reason and status down", e[0])
		}
		if n := d.count("SELECT count(*) FROM monitors WHERE type = 'docker' AND status = 'up'"); n != 10 {
			t.Errorf("%d docker monitors up during the outage, want all 10 to keep their status", n)
		}

		d.stop()
		time.Sleep(5 * time.Minute)
		d.start()
		time.Sleep(5 * time.Minute)
		d.expect("restart during the outage", ch1, lost)
		d.expect("restart during the outage", ch2, lost)

		d.fake.set(func() { d.fake.containers["c3"] = "exited" })
		answers := time.Now()
		d.docker(false, 3*time.Minute)
		d.expect("reachable again", ch1, lost, "monitor.down c3", back)
		if took := d.after(answers, ch1, back); took < 90*time.Second || took > 110*time.Second {
			t.Errorf("reachable after %v, want 90 s of answers", took)
		}
		d.expect("reachable again", ch2, lost, back)
		d.expect("reachable again", other, "monitor.down web")
		d.expect("reachable again", unused)
		_, e := d.alerts(ch2)
		if s := e[1].DowntimeSeconds; s == nil || *s < 19*60 || *s > 21*60 || e[1].Status != "up" {
			t.Errorf("recovery alert = %+v, want downtime of about 20 minutes and status up", e[1])
		}
		if n := d.count("SELECT count(*) FROM docker_outage WHERE open = 1"); n != 0 {
			t.Errorf("%d outages still open", n)
		}
		// The outage is in the history, but not in the uptime.
		for _, table := range []string{"heartbeats_10m", "heartbeats_1h"} {
			down := d.count("SELECT sum(down) FROM " + table + " r JOIN monitors m ON m.id = r.monitor_id WHERE m.name = 'c0'")
			unknown := d.count("SELECT sum(unknown) FROM " + table + " r JOIN monitors m ON m.id = r.monitor_id WHERE m.name = 'c0'")
			if down != 0 || unknown < 15 {
				t.Errorf("%s: %d down, %d unknown; want 0 and at least 15", table, down, unknown)
			}
		}
	})
}

// Docker that answers is never an outage, whatever it says about a container.
func TestDockerAnswersIsNoOutage(t *testing.T) {
	dockerTest(t, map[string]string{"broken": "500", "refused": "403", "exited": "exited"}, func(d *dockerRig) {
		for _, name := range []string{"broken", "refused", "exited", "gone"} {
			ch := d.channel()
			d.monitor(store.CreateMonitorParams{Name: name, Retries: 1}, ch)
			time.Sleep(5*time.Minute + 30*time.Second)
			d.expect(name, ch, "monitor.down "+name)
		}
	})
}

// An outage neither opens nor ends an incident: one that was open stays the same incident until
// Docker says that the container runs again.
func TestDockerOutageKeepsIncidents(t *testing.T) {
	dockerTest(t, map[string]string{"dead": "exited", "fine": "running"}, func(d *dockerRig) {
		ch := d.channel()
		for _, name := range []string{"dead", "fine"} {
			d.monitor(store.CreateMonitorParams{Name: name}, ch)
		}
		want := func(what string, total, open int) {
			t.Helper()
			got, unended := d.count("SELECT count(*) FROM incidents"), d.count("SELECT count(*) FROM incidents i JOIN monitors m ON m.id = i.monitor_id WHERE i.ended_at IS NULL AND m.name = 'dead'")
			if got != total || unended != open {
				t.Errorf("%s: %d incidents, %d open for dead; want %d and %d", what, got, unended, total, open)
			}
		}
		time.Sleep(5 * time.Minute)
		want("before", 1, 1)
		d.docker(true, 10*time.Minute)
		if n := d.count("SELECT count(*) FROM heartbeats_raw WHERE status = 'unknown'"); n < 10 {
			t.Fatalf("%d unknown checks, want an outage", n)
		}
		want("outage", 1, 1)
		d.stop()
		d.start()
		time.Sleep(5 * time.Minute)
		want("restart during the outage", 1, 1)
		d.docker(false, 5*time.Minute)
		want("reachable again, still stopped", 1, 1)
		d.fake.set(func() { d.fake.containers["dead"] = "running" })
		time.Sleep(3 * time.Minute)
		want("recovered", 1, 0)
	})
}

// What each monitor alerts around an outage that starts before its state is known, or while
// it is down. A container that Docker reports as stopped alerts at once, before Docker counts as
// reachable again.
func TestDockerOutagePerMonitor(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after string // container state; "" before = the outage is there from the start
		upsideDown    int64
		want          []string
	}{
		{"new, then running", "", "running", 0, []string{lost, back}},
		{"new, then stopped", "", "exited", 0, []string{lost, "monitor.down web", back}},
		{"stopped meanwhile", "running", "exited", 0, []string{lost, "monitor.down web", back}},
		{"down all along", "exited", "exited", 0, []string{"monitor.down web", lost, back}},
		{"started meanwhile", "exited", "running", 0, []string{"monitor.down web", lost, "monitor.up web", back}},
		{"upside down", "exited", "exited", 1, []string{lost, back}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dockerTest(t, map[string]string{"web": tc.before}, func(d *dockerRig) {
				ch := d.channel()
				d.fake.set(func() { d.fake.down = tc.before == "" })
				d.monitor(store.CreateMonitorParams{Name: "web", UpsideDown: tc.upsideDown}, ch)
				time.Sleep(90 * time.Second)
				d.docker(true, 5*time.Minute)
				d.fake.set(func() { d.fake.containers["web"] = tc.after })
				d.docker(false, 3*time.Minute)
				d.expect("after", ch, tc.want...)
			})
		})
	}
}

// A container that Docker alone cannot read, with a broken list too, is that monitor's own
// failure while Docker answers the others.
func TestDockerSilentForOneMonitor(t *testing.T) {
	for _, outageFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("outage first %v", outageFirst), func(t *testing.T) {
			dockerTest(t, map[string]string{"ok1": "running", "ok2": "running", "bad": "running"}, func(d *dockerRig) {
				ch := d.channel()
				for _, name := range []string{"ok1", "ok2", "bad"} {
					d.monitor(store.CreateMonitorParams{Name: name, Retries: 1}, ch)
					time.Sleep(17 * time.Second)
				}
				want := []string{"monitor.down bad"}
				if outageFirst {
					d.docker(true, 5*time.Minute)
					want = []string{lost, "monitor.down bad", back}
				}
				d.fake.set(func() { d.fake.containers["bad"], d.fake.list = "500", 500 })
				d.docker(false, 10*time.Minute)
				d.expect("bad cannot be read", ch, want...)
				time.Sleep(time.Hour)
				d.expect("an hour later", ch, want...)
				if n := d.count("SELECT sum(down) FROM heartbeats_10m r JOIN monitors m ON m.id = r.monitor_id WHERE m.name = 'bad'"); n < 60 {
					t.Errorf("%d checks of bad count as down, want all of an hour", n)
				}
				d.fake.set(func() { d.fake.containers["bad"] = "running" })
				time.Sleep(2 * time.Minute)
				d.expect("readable again", ch, append(want, "monitor.up bad")...)
			})
		})
	}
}

// Docker that comes and goes is one outage until it answers steadily.
func TestDockerFlapsOneOutage(t *testing.T) {
	dockerTest(t, map[string]string{"a": "running", "b": "exited", "c": "running"}, func(d *dockerRig) {
		ch := d.channel()
		for _, name := range []string{"a", "c"} {
			d.monitor(store.CreateMonitorParams{Name: name}, ch)
			time.Sleep(20 * time.Second)
		}
		time.Sleep(5 * time.Second)
		start := time.Now()
		for range 20 {
			d.docker(true, 2*time.Minute)
			d.docker(false, time.Minute)
		}
		d.expect("an hour of 2 min down, 1 min up", ch, lost)
		d.docker(false, 2*time.Minute)
		d.expect("steady", ch, lost, back)
		_, e := d.alerts(ch)
		if got, want := *e[1].DowntimeSeconds, int64(time.Since(start).Seconds())-3*60; got < want-60 || got > want+60 {
			t.Errorf("downtime %d s, want about %d: until Docker began to answer", got, want)
		}
	})
}

// The counters of a monitor that was down before the outage go on after it, also when Noct
// restarts in between: they are restored from the latest beat, which is one of the outage.
func TestDockerOutageKeepsCounters(t *testing.T) {
	dockerTest(t, map[string]string{"web": "exited"}, func(d *dockerRig) {
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "web", ResendEvery: 100}, ch)
		time.Sleep(5*time.Minute + 30*time.Second)
		const latest = "SELECT retries * 1000 + down_count FROM heartbeats_raw ORDER BY time DESC LIMIT 1"
		before := d.count(latest)
		if before != 6005 {
			t.Fatalf("retries and down count = %d, want 6 and 5", before)
		}
		d.docker(true, 5*time.Minute)
		if got := d.count(latest); got != before {
			t.Errorf("during the outage %d, want %d", got, before)
		}
		d.stop()
		d.start()
		d.docker(false, 5*time.Minute)
		if got := d.count(latest); got <= before {
			t.Errorf("after the outage %d, want it to go on from %d", got, before)
		}
		d.expect("after", ch, "monitor.down web", lost, back)
	})
}

// When the last active docker monitor goes, nobody sees the outage end. It must not hide the
// next one or make it look days long.
func TestDockerOutageWithoutMonitors(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"pause", "pause and restart", "delete", "docker off"} {
		t.Run(how, func(t *testing.T) {
			dockerTest(t, map[string]string{"web": "running"}, func(d *dockerRig) {
				ch := d.channel()
				m := d.monitor(store.CreateMonitorParams{Name: "web"}, ch)
				time.Sleep(30 * time.Second)
				d.docker(true, 5*time.Minute)
				d.expect("first outage", ch, lost)
				switch how {
				case "pause", "pause and restart":
					if err := d.r.Pause(ctx, m.ID); err != nil {
						t.Fatal(err)
					}
					if how != "pause" {
						d.stop()
						d.start()
					}
				case "delete":
					d.r.Remove(m.ID)
					if _, err := d.st.DeleteMonitor(ctx, m.ID); err != nil {
						t.Fatal(err)
					}
				case "docker off":
					d.stop()
					dc := d.dc
					d.dc = nil
					d.start()
					d.stop()
					d.dc = dc
				}
				d.docker(false, 9*24*time.Hour)
				if how != "docker off" {
					d.expect("Docker is back and no monitor is left", ch, lost, back)
				}
				d.docker(true, time.Second)
				switch how {
				case "pause", "pause and restart":
					if err := d.r.Resume(ctx, m.ID); err != nil {
						t.Fatal(err)
					}
				case "delete":
					d.monitor(store.CreateMonitorParams{Name: "web"}, ch)
				case "docker off":
					d.start()
				}
				time.Sleep(5 * time.Minute)
				want := []string{lost, back, lost} // the question whether Docker is there ended the first
				if how == "docker off" {
					want = []string{lost, lost} // nothing could ask
				}
				d.expect("second outage", ch, want...)
				d.docker(false, 3*time.Minute)
				d.expect("second outage over", ch, append(want, back)...)
				if _, e := d.alerts(ch); len(e) > len(want) && e[len(want)].DowntimeSeconds != nil && *e[len(want)].DowntimeSeconds > 600 {
					t.Errorf("downtime %d s counts from the first outage", *e[len(want)].DowntimeSeconds)
				}
			})
		})
	}
}

// Docker comes and goes for hours and one container has stopped: its alert comes at once, the
// others never go down, and Docker's own alerts keep their distance.
func TestDockerFlapsForHours(t *testing.T) {
	for _, tc := range []struct{ up, down time.Duration }{
		{80, 20}, {280, 20}, {150, 10}, {100, 20}, {85, 5}, {60, 60}, {300, 300}, {120, 60}, {10, 10}, {90, 30}, {30, 90}, {20, 40},
	} {
		tc.up, tc.down = tc.up*time.Second, tc.down*time.Second
		const hours = 2 * time.Hour
		t.Run(fmt.Sprint(tc.up, tc.down), func(t *testing.T) {
			c := running(3)
			c["dead"] = "running"
			dockerTest(t, c, func(d *dockerRig) {
				ch := d.channel()
				d.spread(3, 0, ch)
				d.monitor(store.CreateMonitorParams{Name: "dead"}, ch)
				d.docker(true, 3*time.Minute)
				d.fake.set(func() { d.fake.containers["dead"] = "exited" })
				start := time.Now()
				for time.Since(start) < hours {
					d.docker(false, tc.up)
					d.docker(true, tc.down)
				}
				if took := d.after(start, ch, "monitor.down dead"); took > 3*time.Minute {
					t.Errorf("the stopped container alerts after %v", took)
				}
				d.docker(false, 10*time.Minute)
				n := d.tally(ch)
				most := 1 + int(hours/(10*time.Minute))
				if tc.up < 90*time.Second && tc.down > 10*time.Second { // else a question may miss it
					most = 1
				}
				if n["monitor.down dead"] != 1 || n[lost] < 1 || n[lost] > most || n[back] != n[lost] || len(n) != 3 {
					t.Errorf("alerts %v, want one for the container and at most %d for Docker", n, most)
				}
			})
		})
	}
}

// Interruptions that are shorter than an outage alert nobody, however often they come.
func TestDockerShortInterruptions(t *testing.T) {
	for _, retries := range []int64{0, 1, 2} {
		for _, hang := range []bool{false, true} {
			t.Run(fmt.Sprint(retries, hang), func(t *testing.T) {
				dockerTest(t, running(15), func(d *dockerRig) {
					ch := d.channel()
					d.spread(15, retries, ch)
					for _, down := range []time.Duration{20, 20, 20, 12, 5, 5} {
						d.fake.set(func() { d.fake.hang = hang })
						d.docker(true, down*time.Second)
						d.fake.set(func() { d.fake.hang = false })
						d.docker(false, 40*time.Second)
					}
					time.Sleep(5 * time.Minute)
					d.expect("interruptions", ch)
				})
			})
		}
	}
}

// Every outage that is long enough alerts, and soon: a check that finds it, then 20 s of
// silence. One that hangs takes the timeouts longer.
func TestDockerOutageAlertsSoon(t *testing.T) {
	for _, hang := range []bool{false, true} {
		dockerTest(t, running(1), func(d *dockerRig) {
			ch := d.channel()
			d.monitor(store.CreateMonitorParams{Name: "c00", Retries: 5}, ch)
			time.Sleep(59 * time.Second) // the next check is in a second
			d.fake.set(func() { d.fake.hang = hang })
			start := time.Now()
			d.docker(true, 5*time.Minute)
			least, most := 21*time.Second, 31*time.Second
			if hang {
				least, most = most, time.Minute
			}
			if took := d.after(start, ch, lost); took < least || took > most {
				t.Errorf("hang %v: alert after %v, want %v to %v", hang, took, least, most)
			}
			// Every 10 s, and once more for each check.
			d.fake.set(func() {
				if d.fake.asked < 25 || d.fake.asked > 40 {
					t.Errorf("hang %v: asked %d times in 5 minutes", hang, d.fake.asked)
				}
			})
		})
	}
}

// The next outage alerts again, but not within 10 minutes of the last alert.
func TestDockerOutageGap(t *testing.T) {
	for _, restart := range []bool{false, true} {
		dockerTest(t, running(3), func(d *dockerRig) {
			ch := d.channel()
			d.spread(3, 0, ch)
			d.docker(true, 2*time.Minute)
			d.docker(false, 3*time.Minute)
			d.expect("first", ch, lost, back)
			_, e := d.alerts(ch)
			first := e[0].Time
			if restart {
				d.stop()
				d.start()
			}
			d.docker(true, 3*time.Minute)
			d.docker(false, time.Minute)
			d.expect("second outage, within 10 minutes", ch, lost, back)
			d.docker(true, 20*time.Minute)
			d.expect("still down after 10 minutes", ch, lost, back, lost)
			if took := d.after(first.Add(time.Second), ch, lost) + time.Second; took < 10*time.Minute || took > 11*time.Minute {
				t.Errorf("restart %v: second alert %v after the first, want 10 minutes", restart, took)
			}
			d.docker(false, 5*time.Minute)
			d.expect("over", ch, lost, back, lost, back)
		})
	}
}

// A channel that is attached while Docker answers again hears nothing about the outage, one
// attached during it hears both.
func TestDockerOutageNewChannel(t *testing.T) {
	ctx := context.Background()
	dockerTest(t, running(2), func(d *dockerRig) {
		ch, during, after := d.channel(), d.channel(), d.channel()
		d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		m := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(30 * time.Second)
		d.docker(true, 5*time.Minute)
		if err := d.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: during}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		d.expect("attached during the outage", during, lost)
		d.docker(false, 20*time.Second)
		if err := d.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: after}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		d.docker(true, 5*time.Second) // a short silence is part of the same outage
		d.docker(false, 20*time.Second)
		d.stop()
		d.start()
		time.Sleep(10 * time.Minute)
		d.expect("attached after it", after)
		d.expect("attached during the outage", during, lost, back)
		d.expect("the first channel", ch, lost, back)
	})
}

// A broken container list, or a neighbour that fails now and then, never hides a monitor that
// keeps failing.
func TestDockerOwnFailureAlerts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		bad         string // "" = removed
		list        int
		retries     int64
		every, good time.Duration // 0 = no good monitor
		neighbour   string
		outage      bool
		most        time.Duration
	}{
		{name: "alone, inspect and list 500", bad: "500", list: 500, retries: 1, every: 60, most: 2 * time.Minute},
		{name: "alone, inspect 500, list 403", bad: "500", list: 403, retries: 1, every: 60, most: 2 * time.Minute},
		{name: "alone, removed", bad: "", list: 500, retries: 1, every: 60, most: 2 * time.Minute},
		{name: "alone, exited", bad: "exited", list: 500, retries: 1, every: 60, most: 2 * time.Minute},
		{name: "alone, exited, list silent", bad: "exited", list: 503, retries: 1, every: 60, most: 2 * time.Minute},
		{name: "flaky neighbour", bad: "500", list: 500, retries: 1, every: 120, good: 60, neighbour: "flaky", most: 4 * time.Minute},
		{name: "flaky neighbour after an outage", bad: "exited", list: 500, retries: 1, every: 60, good: 60, neighbour: "flaky", outage: true, most: 2 * time.Minute},
		{name: "bad often, good seldom", bad: "500", list: 500, retries: 1, every: 20, good: 300, neighbour: "running", most: time.Minute},
		{name: "bad seldom, good often", bad: "500", list: 500, retries: 1, every: 300, good: 20, neighbour: "running", most: 10 * time.Minute},
		{name: "good hourly", bad: "500", list: 500, retries: 1, every: 60, good: 3600, neighbour: "running", most: 2 * time.Minute},
		{name: "silent, list answers", bad: "502", list: 500, retries: 1, every: 60, good: 60, neighbour: "running", most: 3 * time.Minute},
		{name: "silent after an outage", bad: "502", retries: 1, every: 60, good: 60, neighbour: "running", outage: true, most: 4 * time.Minute},
		{name: "many retries after an outage", bad: "exited", retries: 5, every: 60, good: 60, neighbour: "running", outage: true, most: 6 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dockerTest(t, map[string]string{"bad": "running", "good": "running"}, func(d *dockerRig) {
				ch := d.channel()
				if tc.good > 0 {
					d.monitorEvery(tc.good*time.Second, store.CreateMonitorParams{Name: "good", Retries: 1}, ch)
					time.Sleep(7 * time.Second)
				}
				d.monitorEvery(tc.every*time.Second, store.CreateMonitorParams{Name: "bad", Retries: tc.retries}, ch)
				time.Sleep(13 * time.Second)
				if tc.outage {
					d.docker(true, 5*time.Minute)
				}
				start := time.Now()
				d.fake.set(func() {
					d.fake.list, d.fake.containers["bad"], d.fake.containers["good"] = tc.list, tc.bad, tc.neighbour
					if tc.bad == "" {
						delete(d.fake.containers, "bad")
					}
				})
				d.docker(false, max(30, tc.good/60+5)*time.Minute)
				if took := d.after(start, ch, "monitor.down bad"); took > tc.most {
					t.Errorf("alert after %v, want at most %v", took, tc.most)
				}
				n := d.tally(ch)
				outages := 0
				if tc.outage {
					outages = 1
				}
				if n["monitor.down bad"] != 1 || n["monitor.down good"] != 0 || n[lost] != outages || n[back] != outages {
					t.Errorf("alerts %v, want one for bad and %d outages", n, outages)
				}
			})
		})
	}
}

// Only one monitor gets no answer, and the list does not say why: Docker answers others, so
// after two minutes that monitor alerts, once, and says that it is not known to be down.
func TestDockerSilentAboutOne(t *testing.T) {
	for _, list := range []int{200, 504} {
		well, upsideDown := "running", int64(0)
		if list == 200 {
			well, upsideDown = "exited", 1
		}
		dockerTest(t, map[string]string{"bad": well, "good": "running"}, func(d *dockerRig) {
			ch, other := d.channel(), d.channel()
			for range 2 {
				d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "good"}, other)
				time.Sleep(10 * time.Second)
			}
			d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "bad", Retries: 3, ResendEvery: 1, UpsideDown: upsideDown}, ch)
			time.Sleep(time.Hour - 5*time.Second)
			start := time.Now()
			d.fake.set(func() { d.fake.containers["bad"], d.fake.list = "502", list })
			time.Sleep(40 * time.Minute)
			d.expect("40 minutes", ch, "monitor.down bad")
			_, e := d.alerts(ch)
			if want := "Docker does not answer about bad: docker answered HTTP 502"; len(e) != 1 || e[0].Message != want {
				t.Errorf("alerts %+v, want one that says %q", e, want)
			}
			if took := d.after(start, ch, "monitor.down bad"); took < 2*time.Minute || took > 2*time.Minute+30*time.Second {
				t.Errorf("alert after %v, want about two minutes", took)
			}
			d.stop()
			d.start()
			time.Sleep(30 * time.Minute)
			d.expect("restart", ch, "monitor.down bad")
			if n := d.count("SELECT count(*) FROM heartbeats_raw WHERE status = 'down'"); n != 1 {
				t.Errorf("%d checks count as down, want only the one that alerts", n)
			}
			d.fake.set(func() { d.fake.containers["bad"] = well }) // the list stays as it is
			time.Sleep(70 * time.Minute)
			d.expect("readable again", ch, "monitor.down bad", "monitor.up bad")
			d.expect("the others", other)
		})
	}
}

// A check that begins as its monitor is paused leaves no trace: Docker would wait for an answer
// to a monitor that is no longer checked.
func TestDockerCheckOfPausedMonitor(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		paused := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(time.Minute)
		if err := d.r.Pause(context.Background(), paused.ID); err != nil {
			t.Fatal(err)
		}
		d.r.job(context.Background(), paused.ID)
		d.r.dockerMu.Lock()
		defer d.r.dockerMu.Unlock()
		if d.r.docker.looks[paused.ID] != nil {
			t.Error("an answer to the paused monitor is waited for")
		}
	})
}

// Docker answers the list but no check: that is one alert for all, also with many monitors
// and long timeouts, and no monitor goes down.
func TestDockerSilentAboutAll(t *testing.T) {
	for _, n := range []int{1, 6, 15} {
		dockerTest(t, running(n), func(d *dockerRig) {
			ch := d.channel()
			d.spread(n, 0, ch)
			d.fake.set(func() { d.fake.deaf = true })
			start := time.Now()
			time.Sleep(20 * time.Minute)
			d.expect("inspect hangs", ch, lost)
			_, e := d.alerts(ch)
			if len(e) == 0 || !strings.Contains(e[0].Message, "answers the container list, but") || !strings.Contains(e[0].Message, fmt.Sprintf(" %d ", n)) {
				t.Errorf("alert %+v, want it to say that the list is answered, and for %d monitors", e, n)
			}
			if took := d.after(start, ch, lost); took < 2*time.Minute || took > 4*time.Minute {
				t.Errorf("%d monitors: alert after %v, want 2 to 4 minutes", n, took)
			}
			d.stop()
			d.start()
			time.Sleep(10 * time.Minute)
			d.expect("restart", ch, lost)
			d.fake.set(func() { d.fake.deaf = false })
			time.Sleep(5 * time.Minute)
			d.expect("answers", ch, lost, back)
		})
	}
}

// A Docker that is slow, but answers within the timeouts, is never unknown for long: whatever
// hung before, a container that stops then alerts.
func TestDockerSlowAfterHang(t *testing.T) {
	for _, tc := range []struct {
		inspect, list  time.Duration
		timeout, every int64
		hangs          int
	}{
		{6, 6, 10, 30, 1}, {7, 0, 30, 60, 4}, {7, 6, 30, 60, 4}, {59, 59, 60, 60, 2}, {6, 6, 10, 3600, 1},
	} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			dockerTest(t, running(3), func(d *dockerRig) {
				ch := d.channel()
				d.fake.set(func() { d.fake.inspectTakes, d.fake.listTakes = tc.inspect*time.Second, tc.list*time.Second })
				for i := range 3 {
					d.monitorEvery(time.Duration(tc.every)*time.Second, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i), TimeoutS: tc.timeout}, ch)
				}
				time.Sleep(2 * time.Minute)
				for range tc.hangs {
					d.fake.set(func() { d.fake.hang = true })
					time.Sleep(time.Minute)
					d.fake.set(func() { d.fake.hang = false })
					time.Sleep(2 * time.Minute)
				}
				if n := d.tally(ch); n["monitor.down c00"]+n["monitor.down c01"]+n["monitor.down c02"] > 0 {
					t.Errorf("alerts %v, but every container runs", n)
				}
				d.fake.set(func() { d.fake.containers["c00"] = "exited" })
				start := time.Now()
				time.Sleep(time.Duration(tc.every+tc.timeout)*time.Second + 5*time.Minute)
				if took := d.after(start, ch, "monitor.down c00"); took > time.Duration(tc.every+tc.timeout)*time.Second {
					t.Errorf("the stopped container alerts after %v", took)
				}
				if n := d.tally(ch); n[lost] != n[back] {
					t.Errorf("alerts %v, want each outage to end", n)
				}
			})
		})
	}
}

// Between two alerts that Docker is unreachable there are 10 minutes for each channel, not for
// all: one that was told of another outage long ago, or of none, hears of this one at once.
func TestDockerOutageGapPerChannel(t *testing.T) {
	ctx := context.Background()
	dockerTest(t, running(2), func(d *dockerRig) {
		early, late := d.channel(), d.channel()
		d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c00"}, early)
		m := d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "c01"})
		time.Sleep(time.Minute)
		outage := func() { d.docker(true, 2*time.Minute); d.docker(false, 4*time.Minute) }
		outage() // at 0
		if err := d.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: m.ID, NotificationID: late}); err != nil {
			t.Fatal(err)
		}
		outage() // at 6 minutes
		d.expect("told 6 minutes ago", early, lost, back)
		d.expect("never told", late, lost, back)
		outage() // at 12 minutes
		d.expect("told 12 minutes ago", early, lost, back, lost, back)
		d.expect("told 6 minutes ago", late, lost, back)
	})
}

// The end of an outage does not wait for the next check of an hourly monitor, although Docker
// is too slow for the question whether it is there. While it answers no check, the outage does
// not end, whatever else it answers, and also not after a restart.
func TestDockerOutageEndNeedsCheck(t *testing.T) {
	for _, deaf := range []bool{false, true} {
		dockerTest(t, running(1), func(d *dockerRig) {
			ch := d.channel()
			d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c00"}, ch)
			time.Sleep(time.Hour - 5*time.Second)
			d.fake.set(func() { d.fake.hang, d.fake.deaf = !deaf, deaf })
			time.Sleep(10 * time.Minute)
			d.expect("hangs", ch, lost)
			if deaf {
				d.stop()
				d.start()
				time.Sleep(20 * time.Minute)
				d.expect("restart", ch, lost)
			}
			d.fake.set(func() {
				d.fake.hang, d.fake.deaf, d.fake.inspectTakes, d.fake.listTakes = false, false, 6*time.Second, 6*time.Second
			})
			time.Sleep(5 * time.Minute)
			d.expect("slow", ch, lost, back)
		})
	}
}

// One monitor of many without a channel gets no answer: that is no news for the other channels.
func TestDockerSilentWithoutChannel(t *testing.T) {
	dockerTest(t, map[string]string{"bad": "502", "good": "running"}, func(d *dockerRig) {
		ch := d.channel()
		d.fake.set(func() { d.fake.list = 504 })
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "good"}, ch)
		time.Sleep(time.Minute)
		d.monitor(store.CreateMonitorParams{Name: "bad"})
		time.Sleep(3 * time.Hour)
		d.expect("only good has a channel", ch)
	})
}

// A proxy that never answers the list does not turn a short interruption into an outage, and
// does not keep a real one open.
func TestDockerListAlwaysSilent(t *testing.T) {
	dockerTest(t, running(1), func(d *dockerRig) {
		ch := d.channel()
		d.fake.set(func() { d.fake.list = 504 })
		d.monitorEvery(5*time.Minute, store.CreateMonitorParams{Name: "c00"}, ch)
		time.Sleep(5*time.Minute - 2*time.Second)
		d.docker(true, 12*time.Second)
		d.docker(false, 5*time.Minute)
		d.expect("12 s", ch)
		d.docker(true, 10*time.Minute)
		d.expect("10 minutes", ch, lost)
		d.docker(false, 10*time.Minute)
		d.expect("answers", ch, lost, back)
	})
}

// "Reachable" does not go out while Docker goes away again, also when the monitors are checked
// too seldom to see that.
func TestDockerSteadyWithSlowMonitors(t *testing.T) {
	dockerTest(t, running(1), func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c00"}, ch)
		time.Sleep(time.Hour - 5*time.Second)
		d.docker(true, 5*time.Minute)
		for range 20 {
			d.docker(false, 80*time.Second)
			d.docker(true, 15*time.Second)
		}
		d.expect("comes and goes", ch, lost)
		d.docker(false, 80*time.Second)
		d.expect("80 s of answers", ch, lost)
		d.docker(false, 30*time.Second)
		d.expect("110 s of answers", ch, lost, back)
	})
}

// What must not wait for the next check of an hourly monitor: the end of an outage after a
// restart, and an alert that the 10 minutes held back.
func TestDockerOutageWithoutChecks(t *testing.T) {
	dockerTest(t, running(1), func(d *dockerRig) {
		ch := d.channel()
		d.monitorEvery(time.Hour, store.CreateMonitorParams{Name: "c00"}, ch)
		time.Sleep(time.Hour - 5*time.Second)
		d.docker(true, 2*time.Minute)
		d.expect("outage", ch, lost)
		d.stop()
		d.start()
		d.docker(false, 110*time.Second)
		d.expect("back after a restart", ch, lost, back)

		m := d.r.get(1)
		m.mu.Lock()
		row := m.row
		m.mu.Unlock()
		d.docker(true, 0)
		if err := d.r.Updated(context.Background(), row, true); err != nil { // checks at once
			t.Fatal(err)
		}
		time.Sleep(5 * time.Minute)
		d.expect("second outage, too early to alert", ch, lost, back)
		time.Sleep(2 * time.Minute)
		d.expect("10 minutes after the first alert", ch, lost, back, lost)
	})
}

// A monitor that is paused during an outage is not checked again and does not keep it open.
func TestDockerOutagePausedMonitor(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		m := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch)
		time.Sleep(30 * time.Second)
		d.docker(true, 5*time.Minute)
		if err := d.r.Pause(context.Background(), m.ID); err != nil {
			t.Fatal(err)
		}
		const beats = "SELECT count(*) FROM heartbeats_raw WHERE monitor_id = 2"
		before := d.count(beats)
		d.docker(false, 5*time.Minute)
		d.expect("back", ch, lost, back)
		if after := d.count(beats); after != before {
			t.Errorf("%d checks of a paused monitor", after-before)
		}
	})
}

// A monitor that is edited around an outage starts over and is judged by what Docker says.
func TestDockerOutageEdit(t *testing.T) {
	for _, tc := range []struct {
		during bool
		want   []string
	}{{true, []string{lost, "monitor.down web", back}}, {false, []string{lost, "monitor.down web", back}}} {
		dockerTest(t, map[string]string{"a": "running", "web": "running", "web2": "exited"}, func(d *dockerRig) {
			ch := d.channel()
			d.monitor(store.CreateMonitorParams{Name: "a"}, ch)
			time.Sleep(10 * time.Second)
			m := d.monitor(store.CreateMonitorParams{Name: "web"}, ch)
			time.Sleep(20 * time.Second)
			d.docker(true, 5*time.Minute)
			if !tc.during {
				d.docker(false, 40*time.Second)
			}
			m.Config = `{"containers":["web2"]}`
			if err := d.r.Updated(context.Background(), m, true); err != nil {
				t.Fatal(err)
			}
			d.docker(tc.during, time.Minute)
			d.docker(false, 10*time.Minute)
			d.expect(fmt.Sprintf("edited during the outage %v", tc.during), ch, tc.want...)
		})
	}
}

// Docker monitors that hang do not hold up the others, and the outage is still one alert.
func TestDockerHangLeavesWorkers(t *testing.T) {
	for _, tc := range []struct {
		timeout int64
		every   time.Duration
	}{{50, 60}, {10, 20}} {
		dockerTest(t, running(80), func(d *dockerRig) {
			ch, other := d.channel(), d.channel()
			d.fake.set(func() { d.fake.hang = true })
			d.monitorEvery(20*time.Second, store.CreateMonitorParams{Name: "tcp", Type: "tcp", Config: `{"host":"127.0.0.1","port":1}`}, other)
			for i := range 80 {
				d.monitorEvery(tc.every*time.Second, store.CreateMonitorParams{Name: fmt.Sprintf("c%02d", i), Retries: 1, TimeoutS: tc.timeout}, ch)
			}
			time.Sleep(6 * time.Minute)
			d.expect("hangs", ch, lost)
			if n := d.count("SELECT max(gap) FROM (SELECT time - lag(time) OVER (ORDER BY time) AS gap FROM heartbeats_raw WHERE monitor_id = 1)"); n > 21_000 {
				t.Errorf("%+v: another monitor waited %d ms for its check every 20 s", tc, n)
			}
			if d.r.Stalled() {
				t.Errorf("%+v: stalled", tc)
			}
		})
	}
}

// maintain starts a maintenance window for some monitors now.
func (d *dockerRig) maintain(for_ time.Duration, monitors ...int64) {
	d.t.Helper()
	ctx, now := context.Background(), time.Now()
	w, err := d.st.CreateMaintenanceWindow(ctx, store.CreateMaintenanceWindowParams{
		Name: "w", Target: "monitors", Kind: "once",
		StartsAt: new(now.UnixMilli()), EndsAt: new(now.Add(for_).UnixMilli()),
	})
	if err != nil {
		d.t.Fatal(err)
	}
	for _, id := range monitors {
		if err := d.st.AddMaintenanceMonitor(ctx, store.AddMaintenanceMonitorParams{WindowID: w.ID, MonitorID: id}); err != nil {
			d.t.Fatal(err)
		}
	}
	if err := d.r.ReloadMaintenance(ctx); err != nil {
		d.t.Fatal(err)
	}
}

// status compares the status of a monitor and that of its latest check.
func (d *dockerRig) status(what string, id int64, want string) {
	d.t.Helper()
	synctest.Wait()
	var got string
	if err := d.st.R.QueryRow(`SELECT status || ' ' || (SELECT status FROM heartbeats_raw WHERE monitor_id = m.id ORDER BY time DESC LIMIT 1)
FROM monitors m WHERE id = ?`, id).Scan(&got); err != nil {
		d.t.Fatal(err)
	}
	if got != want {
		d.t.Errorf("%s: monitor %d is %q, want %q", what, id, got, want)
	}
}

// R6: a monitor in a maintenance window shows maintenance while Docker is away, and its channel
// hears of the outage only when the window is over and Docker is still away.
func TestDockerOutageInMaintenance(t *testing.T) {
	for _, restart := range []bool{false, true} {
		dockerTest(t, running(2), func(d *dockerRig) {
			ch, planned := d.channel(), d.channel()
			m := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch).ID
			p := d.monitor(store.CreateMonitorParams{Name: "c01"}, planned).ID
			time.Sleep(30 * time.Second)
			d.maintain(20*time.Minute, p)
			d.docker(true, 5*time.Minute)
			d.status("in the window", p, "maintenance maintenance")
			d.status("no window", m, "up unknown")
			d.expect("in the window", planned)
			d.expect("no window", ch, lost)
			if _, events := d.alerts(ch); !strings.Contains(events[0].Message, "1 docker monitor ") {
				t.Errorf("message %q, want 1 monitor affected", events[0].Message)
			}
			if restart {
				d.stop()
				d.start()
			}
			time.Sleep(15*time.Minute - time.Second)
			d.status("still in the window", p, "maintenance maintenance")
			d.expect("still in the window", planned)
			time.Sleep(time.Minute)
			d.status("after the window", p, "pending unknown")
			d.expect("after the window", planned, lost)
			d.docker(false, 5*time.Minute)
			d.status("Docker is back", p, "up up")
			d.expect("planned", planned, lost, back)
			d.expect("no window", ch, lost, back)
			if n := d.count("SELECT count(*) FROM heartbeats_1h WHERE down > 0"); n != 0 {
				t.Errorf("%d hours with a failed check, want 0", n)
			}
		})
	}
}

// Docker is taken down on purpose, in a window for every monitor: nobody hears of it, neither
// while it is away nor when it is back.
func TestDockerOutagePlanned(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		a := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch).ID
		b := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch).ID
		time.Sleep(30 * time.Second)
		d.maintain(20*time.Minute, a, b)
		d.docker(true, 19*time.Minute+50*time.Second)
		d.docker(false, 10*time.Minute)
		d.status("after the window", a, "up up")
		d.expect("all of it", ch)
	})
}

// A window that starts during an outage shows at once. The channel was told of the outage, so it
// is told of its end too.
func TestDockerMaintenanceStartsInOutage(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		a := d.monitor(store.CreateMonitorParams{Name: "c00"}, ch).ID
		b := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch).ID
		time.Sleep(30 * time.Second)
		d.docker(true, 5*time.Minute)
		d.maintain(20*time.Minute, a, b)
		d.status("the window starts", a, "maintenance unknown")
		time.Sleep(5 * time.Minute)
		d.docker(false, 5*time.Minute)
		d.expect("back in the window", ch, lost, back)
		d.status("back in the window", b, "up up")
	})
}

// Docker does not answer about one container. In a window that is planned, and after it the
// monitor alerts when it has failed as long as any other.
func TestDockerSilentAboutOneInMaintenance(t *testing.T) {
	dockerTest(t, running(2), func(d *dockerRig) {
		ch := d.channel()
		d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		b := d.monitor(store.CreateMonitorParams{Name: "c01"}, ch).ID
		time.Sleep(30 * time.Second)
		d.maintain(20*time.Minute, b)
		d.fake.set(func() { d.fake.containers["c01"] = "503" })
		time.Sleep(20*time.Minute + 110*time.Second)
		d.expect("the first two minutes after the window", ch)
		d.status("after the window", b, "pending unknown")
		time.Sleep(time.Minute)
		d.expect("after that", ch, "monitor.down c01")
		d.fake.set(func() { d.fake.containers["c01"] = "running" })
		time.Sleep(2 * time.Minute)
		d.expect("it runs", ch, "monitor.down c01", "monitor.up c01")
	})
}

// What counts is the window, not the latest check: an outage that others find is not told for a
// monitor in a window that has not been checked since.
func TestDockerMaintenanceWithoutCheck(t *testing.T) {
	for _, tc := range []struct {
		name          string
		checkedInside bool
	}{{"the window started after the latest check", false}, {"the latest check was in the window and passed", true}} {
		t.Run(tc.name, func(t *testing.T) {
			dockerTest(t, running(4), func(d *dockerRig) {
				ch, planned := d.channel(), d.channel()
				p := d.monitorEvery(4*time.Minute, store.CreateMonitorParams{Name: "c00"}, planned).ID
				time.Sleep(time.Second)
				d.monitor(store.CreateMonitorParams{Name: "c01"}, ch)
				d.monitor(store.CreateMonitorParams{Name: "c02"}, ch)
				time.Sleep(10 * time.Second)
				d.monitor(store.CreateMonitorParams{Name: "c03"}, ch) // the one to ask again, not c00
				time.Sleep(20 * time.Second)
				d.maintain(20*time.Minute, p)
				if tc.checkedInside {
					time.Sleep(3*time.Minute + 45*time.Second)
				}
				d.docker(true, 3*time.Minute)
				d.expect("no window", ch, lost)
				d.expect("in the window", planned)
			})
		})
	}
}

// Nor when it is resumed in the window, or when the window ends, before its next check ends.
func TestDockerMaintenanceDuringCheck(t *testing.T) {
	ctx := context.Background()
	dockerTest(t, running(2), func(d *dockerRig) {
		ch, planned := d.channel(), d.channel()
		d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		p := d.monitor(store.CreateMonitorParams{Name: "c01", TimeoutS: 50}, planned).ID
		time.Sleep(30 * time.Second)
		d.maintain(10*time.Minute, p)
		d.fake.set(func() { d.fake.hang = true })
		time.Sleep(5 * time.Minute)
		if err := d.r.Pause(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := d.r.Resume(ctx, p); err != nil {
			t.Fatal(err)
		}
		time.Sleep(45 * time.Second)
		d.expect("resumed", planned)
		time.Sleep(5 * time.Minute) // 45 s after the window
		d.expect("the first check after the window goes on", planned)
		time.Sleep(20 * time.Second) // it began when the one from the window gave up, 10 s into it
		d.expect("it had no answer", planned, lost)
	})
}

// Nor when it was made in the window and waits for its first check.
func TestDockerMaintenanceBeforeFirstCheck(t *testing.T) {
	ctx := context.Background()
	dockerTest(t, running(2), func(d *dockerRig) {
		ch, planned := d.channel(), d.channel()
		d.monitor(store.CreateMonitorParams{Name: "c00"}, ch)
		time.Sleep(30 * time.Second)
		d.docker(true, 5*time.Minute)
		row, err := d.st.CreateMonitor(ctx, store.CreateMonitorParams{
			Name: "c01", Type: "docker", Config: `{"containers":["c01"]}`, IntervalS: 60, TimeoutS: 10, Status: "pending", Tags: "[]",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := d.st.AddMonitorNotification(ctx, store.AddMonitorNotificationParams{MonitorID: row.ID, NotificationID: planned}); err != nil {
			t.Fatal(err)
		}
		d.maintain(20*time.Minute, row.ID)
		if err := d.r.AddedWithin(row, 1000*time.Hour); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		d.expect("no window", ch, lost)
		d.expect("in the window", planned)
	})
}
