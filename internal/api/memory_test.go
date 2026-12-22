package api

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/memory"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

type memoryNow struct {
	SampledAt  *time.Time
	Docker     string
	Containers []ContainerMemory
}

type memoryHistory struct {
	Series []struct {
		Name   string
		Points []MemoryPoint
	}
}

func TestMemoryNow(t *testing.T) {
	srv := newTestServerDocker(t, "", false, fakeDocker(t))
	c := newClient(t, srv)
	if res := c.do("GET", "/memory", nil, nil); res.StatusCode != 401 {
		t.Errorf("without login = %d, want 401", res.StatusCode)
	}
	c.do("POST", "/auth/setup", admin, nil)
	var got memoryNow
	if res := c.do("GET", "/memory", nil, &got); res.StatusCode != 200 || got.SampledAt != nil || got.Docker != "ok" || got.Containers == nil {
		t.Errorf("before the first sample = %d %+v", res.StatusCode, got)
	}

	// Two days of web growing 5 MiB an hour, then one real sample.
	ctx, now := context.Background(), time.Now()
	id, err := c.store().UpsertMemorySeries(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	for h := range 48 {
		at := now.Add(time.Duration(h-48) * time.Hour)
		if err := c.store().UpsertMemory10m(ctx, store.UpsertMemory10mParams{SeriesID: id, Bucket: floorMs(at, 10*time.Minute), Used: float64((100 + 5*h) << 20)}); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := testServers.Load(srv.URL)
	if err := s.(*Server).Memory.Sample(ctx, now); err != nil {
		t.Fatal(err)
	}
	c.do("GET", "/memory", nil, &got)
	if got.SampledAt == nil || len(got.Containers) != 1 {
		t.Fatalf("after a sample = %+v", got)
	}
	w := got.Containers[0]
	if w.Name != "web" || w.UsedBytes != 300<<20 || w.LimitBytes == nil || *w.LimitBytes != 512<<20 || w.Growth == nil || w.Growth.BytesPerDay < 100<<20 {
		t.Errorf("web = %+v growth %+v", w, w.Growth)
	}
}

// A memory monitor goes through the same states and alerts as any other type.
func TestMemoryMonitor(t *testing.T) {
	srv := newTestServerDocker(t, "", false, fakeDocker(t)) // web uses 300 of its 512 MiB
	c := newClient(t, srv)
	c.do("POST", "/auth/setup", admin, nil)
	s, _ := testServers.Load(srv.URL)
	if err := s.(*Server).Memory.Sample(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	in := func(cfg map[string]any) map[string]any {
		return map[string]any{"name": "ram", "type": "memory", "retries": 0, "memory": cfg}
	}
	web := []string{"web"}
	for name, cfg := range map[string]map[string]any{
		"percent over 100": {"containers": web, "threshold": 101},
		"no containers":    {"containers": []string{}, "threshold": 90},
		"no threshold":     {"containers": web},
		"bad name":         {"containers": []string{"a/b"}, "threshold": 90},
	} {
		if res := c.do("POST", "/monitors", in(cfg), nil); res.StatusCode != 422 && res.StatusCode != 400 {
			t.Errorf("%s = %d, want a validation error", name, res.StatusCode)
		}
	}
	var m Monitor
	if res := c.do("POST", "/monitors", in(map[string]any{"containers": web, "threshold": 90}), &m); res.StatusCode != 201 {
		t.Fatalf("create = %d", res.StatusCode)
	}
	status := func(want MonitorStatus) func() bool {
		return func() bool { got, _ := c.monitor(m.Id); return got.Status == want }
	}
	waitFor(t, "58% is below 90%", status(Up))
	if got := c.list()[0].Target; got != "RAM web < 90%" {
		t.Errorf("target = %q", got)
	}
	var put Monitor
	if res := c.do("PUT", "/monitors/"+itoa(m.Id), in(map[string]any{"containers": web, "threshold": 200, "unit": "mb"}), &put); res.StatusCode != 200 || put.Memory == nil || put.Memory.Threshold != 200 || *put.Memory.Unit != "mb" {
		t.Fatalf("update = %d %+v", res.StatusCode, put.Memory)
	}
	waitFor(t, "300 MB is over 200 MB", status(Down))
}

func TestMemoryDockerOff(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	var got memoryNow
	if res := c.do("GET", "/memory", nil, &got); res.StatusCode != 200 || got.Docker != "off" {
		t.Errorf("= %d %+v, want 200 off", res.StatusCode, got)
	}
}

func TestMemoryHistory(t *testing.T) {
	c := newClient(t, newTestServer(t, "", false))
	c.do("POST", "/auth/setup", admin, nil)
	ctx := context.Background()
	hour := time.Now().Add(-3 * time.Hour).Truncate(time.Hour)
	for name, base := range map[string]int64{memory.HostSeries: 1000, "web": 100} {
		id, err := c.store().UpsertMemorySeries(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		for i, extra := range []int64{0, 10, 50} { // at :00, :01 and :10
			at := hour.Add([]time.Duration{0, time.Minute, 10 * time.Minute}[i]).UnixMilli()
			if err := c.store().InsertMemoryRaw(ctx, store.InsertMemoryRawParams{SeriesID: id, Time: at, UsedBytes: base + extra}); err != nil {
				t.Fatal(err)
			}
			if err := c.store().UpsertMemory10m(ctx, store.UpsertMemory10mParams{SeriesID: id, Bucket: at - at%600_000, Used: float64(base + extra)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	get := func(from time.Time, q url.Values) (memoryHistory, int) {
		q.Set("from", from.UTC().Format(time.RFC3339))
		var out memoryHistory
		res := c.do("GET", "/memory/history?"+q.Encode(), nil, &out)
		return out, res.StatusCode
	}
	for res, want := range map[string]struct {
		n         int
		used, max int64 // of the first point
	}{"raw": {3, 1000, 1000}, "10m": {2, 1005, 1010}, "1h": {1, 1020, 1050}} {
		h, code := get(hour, url.Values{"resolution": {res}})
		if code != 200 || len(h.Series) != 1 || h.Series[0].Name != "" || len(h.Series[0].Points) != want.n {
			t.Fatalf("host %s = %d %+v", res, code, h)
		}
		if p := h.Series[0].Points[0]; p.UsedBytes != want.used || p.MaxBytes != want.max || !p.Time.Equal(hour) {
			t.Errorf("host %s first point = %+v, want %+v", res, p, want)
		}
	}
	h, code := get(hour, url.Values{"name": {"web", "nope"}})
	if code != 200 || len(h.Series) != 2 || h.Series[0].Name != "web" || len(h.Series[0].Points) != 2 || h.Series[1].Points == nil || len(h.Series[1].Points) != 0 {
		t.Errorf("by name = %d %+v", code, h)
	}
	for why, tc := range map[string]struct {
		from time.Time
		res  string
	}{
		"future from":      {time.Now().Add(time.Hour), "10m"},
		"raw over a day":   {time.Now().Add(-48 * time.Hour), "raw"},
		"past 30 days":     {time.Now().Add(-31 * 24 * time.Hour), "1h"},
		"unknown interval": {hour, "5m"},
	} {
		if _, code := get(tc.from, url.Values{"resolution": {tc.res}}); code != 422 {
			t.Errorf("%s = %d, want 422", why, code)
		}
	}
}
