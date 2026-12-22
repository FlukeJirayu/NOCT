package memory

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/docker"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const meminfo = `MemTotal:       65830108 kB
MemFree:         1414136 kB
MemAvailable:   56593364 kB
Buffers:          123456 kB
SwapTotal:       4194300 kB
SwapFree:        3943260 kB
HugePages_Total:       0
`

func TestParseMeminfo(t *testing.T) {
	h, err := parseMeminfo(strings.NewReader(meminfo))
	want := Host{Total: 65830108 << 10, Used: (65830108 - 56593364) << 10, Cache: (56593364 - 1414136) << 10, Free: 1414136 << 10, SwapTotal: 4194300 << 10, SwapUse: (4194300 - 3943260) << 10}
	if err != nil || h != want {
		t.Errorf("got %+v %v, want %+v", h, err, want)
	}
	h, err = parseMeminfo(strings.NewReader("MemTotal: 100 kB\nMemFree: 60 kB\nMemAvailable: 50 kB\n"))
	if err != nil || h.Cache != 0 || h.Used+h.Cache+h.Free != h.Total {
		t.Errorf("MemFree above MemAvailable: %+v %v", h, err)
	}
	if _, err := parseMeminfo(strings.NewReader("garbage\n")); err == nil {
		t.Error("garbage accepted")
	}
}

// setup returns a collector whose Docker has web and db running and job stopped. While
// down is set, Docker answers 500.
func setup(t *testing.T) (c *Collector, st *store.Store, down *atomic.Bool) {
	t.Helper()
	down = &atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		switch r.URL.Path {
		case "/containers/json":
			_, _ = fmt.Fprint(w, `[{"Names":["/web"],"State":"running","Labels":{"com.docker.compose.project":"shop"}},{"Names":["/db"],"State":"running"},{"Names":["/gone"],"State":"running"},{"Names":["/job"],"State":"exited"}]`)
		case "/containers/web/json":
			_, _ = fmt.Fprint(w, `{"Name":"/web","State":{"Status":"running","StartedAt":"2026-12-22T10:00:00Z"},"HostConfig":{"Memory":1000}}`)
		case "/containers/db/json":
			_, _ = fmt.Fprint(w, `{"Name":"/db","State":{"Status":"running","StartedAt":"2026-12-22T10:00:00Z"},"HostConfig":{"Memory":0}}`)
		case "/containers/web/stats":
			_, _ = fmt.Fprint(w, `{"memory_stats":{"usage":700,"limit":1000,"stats":{"inactive_file":200}}}`)
		case "/containers/db/stats":
			_, _ = fmt.Fprint(w, `{"memory_stats":{"usage":300,"stats":{"inactive_file":0}}}`)
		case "/containers/job/json", "/containers/job/stats":
			t.Error("asked for a stopped container")
		default: // gone: removed after the list was read
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	dc, err := docker.New("tcp://" + strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(context.Background(), filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c = NewCollector(st, dc, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.meminfo = filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(c.meminfo, []byte(meminfo), 0o600); err != nil {
		t.Fatal(err)
	}
	return c, st, down
}

func TestSampleStoresAndRollsUp(t *testing.T) {
	ctx := context.Background()
	c, st, _ := setup(t)
	at := time.Date(2026, 12, 22, 12, 0, 30, 0, time.UTC)
	for i := range 2 { // two samples in one 10m bucket
		if err := c.Sample(ctx, at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	got := c.Latest().Containers
	if len(got) != 2 || got[0].Name != "web" || got[0].Used != 500 || got[0].Limit != 1000 || got[0].Project != "shop" || got[1].Used != 300 || got[1].Limit != 0 {
		t.Fatalf("containers = %+v", got)
	}
	for name, used := range map[string]int64{"web": 500, "db": 300, HostSeries: (65830108 - 56593364) << 10} {
		id, err := st.GetMemorySeries(ctx, name)
		if err != nil {
			t.Fatalf("series %q: %v", name, err)
		}
		raw, _ := st.ListMemoryRaw(ctx, store.ListMemoryRawParams{SeriesID: id, Time_2: at.Add(time.Hour).UnixMilli()})
		if len(raw) != 2 || raw[0].UsedBytes != used {
			t.Errorf("%q raw = %+v", name, raw)
		}
		roll, _ := st.ListMemory10m(ctx, store.ListMemory10mParams{SeriesID: id, Bucket_2: at.Add(time.Hour).UnixMilli()})
		if len(roll) != 1 || roll[0].AvgBytes != float64(used) || roll[0].MaxBytes != used || roll[0].Bucket != at.Truncate(10*time.Minute).UnixMilli() {
			t.Errorf("%q 10m = %+v", name, roll)
		}
	}
}

func TestSampleDockerDown(t *testing.T) {
	ctx := context.Background()
	c, st, down := setup(t)
	down.Store(true)
	if err := c.Sample(ctx, time.Now()); err == nil {
		t.Error("no error while Docker is down")
	}
	s := c.Latest()
	if s.DockerErr == nil || s.Host == nil || len(s.Containers) != 0 {
		t.Errorf("snapshot = %+v", s)
	}
	if _, err := st.GetMemorySeries(ctx, HostSeries); err != nil {
		t.Errorf("host sample not stored: %v", err)
	}
	down.Store(false)
	if err := c.Sample(ctx, time.Now()); err != nil || c.Latest().DockerErr != nil || len(c.Latest().Containers) != 2 {
		t.Errorf("after recovery: %v %+v", err, c.Latest())
	}
}

func TestRollupAverage(t *testing.T) {
	ctx := context.Background()
	_, st, _ := setup(t)
	for _, v := range []float64{100, 200, 600} {
		if err := st.UpsertMemory10m(ctx, store.UpsertMemory10mParams{SeriesID: 1, Bucket: 0, Used: v}); err != nil {
			t.Fatal(err)
		}
	}
	var n, lo, hi int64
	var avg float64
	if err := st.R.QueryRow(`SELECT samples, avg_bytes, min_bytes, max_bytes FROM memory_10m`).Scan(&n, &avg, &lo, &hi); err != nil || n != 3 || avg != 300 || lo != 100 || hi != 600 {
		t.Errorf("samples %d avg %v min %d max %d (%v)", n, avg, lo, hi, err)
	}
}

func TestGrowthOf(t *testing.T) {
	now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	const mb = 1 << 20
	series := func(hours int, f func(h int) int64) (out []Minimum) { // h = hours since the first
		for h := range hours {
			out = append(out, Minimum{Hour: now.Add(time.Duration(h-hours) * time.Hour), Bytes: f(h) * mb})
		}
		return out
	}
	long := now.Add(-30 * 24 * time.Hour)
	for _, tc := range []struct {
		name    string
		mins    []Minimum
		started time.Time
		want    bool
	}{
		{"steady leak", series(168, func(h int) int64 { return 200 + int64(h) }), long, true},
		{"leak under a saw-tooth", series(168, func(h int) int64 { return 200 + int64(h) + int64(h%6)*30 }), long, true},
		{"leak that began two days ago", series(168, func(h int) int64 { return 200 + 4*int64(max(0, h-120)) }), long, true},
		{"flat", series(168, func(int) int64 { return 200 }), long, false},
		{"daily rhythm", series(168, func(h int) int64 {
			if h%24 < 12 {
				return 500
			}
			return 200
		}), long, false},
		{"one step up", series(168, func(h int) int64 {
			if h < 100 {
				return 200
			}
			return 500
		}), long, false},
		{"rise under 50 MiB", series(168, func(h int) int64 { return 20 + int64(h)/5 }), long, false},
		{"rise under 20%", series(168, func(h int) int64 { return 4000 + int64(h) }), long, false},
		{"under a day of data", series(20, func(h int) int64 { return 200 + 20*int64(h) }), long, false},
		{"restarted 20 hours ago", series(168, func(h int) int64 { return 200 + int64(h) }), now.Add(-20 * time.Hour), false},
		{"climb after a start", append(series(168, func(h int) int64 { return 10 }), Minimum{Hour: now.Add(-time.Hour), Bytes: 900 * mb}), now.Add(-2 * time.Hour), false},
		{"no data", nil, long, false},
	} {
		if g := GrowthOf(tc.mins, tc.started, now); (g != nil) != tc.want {
			t.Errorf("%s: growth = %+v, want %v", tc.name, g, tc.want)
		}
	}
	g := GrowthOf(series(168, func(h int) int64 { return 200 + int64(h) }), long, now)
	if g == nil || g.BytesPerDay != 24*mb {
		t.Errorf("1 MiB an hour = %+v, want 24 MiB a day", g)
	}
}
