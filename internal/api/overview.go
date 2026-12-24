package api

import (
	"context"
	"math"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// totals are the summed beats of one monitor. ms covers http monitors only.
type totals struct {
	up, down, msN int64
	msSum         float64
}

func (t *totals) add(r store.OverviewTotals10mRow) {
	t.up += r.Up
	t.down += r.Down
	if r.Type == "http" {
		t.msSum += r.MsSum
		t.msN += r.MsN
	}
}

func (t totals) uptime() (float64, bool) {
	return float64(t.up) / float64(t.up+t.down), t.up+t.down > 0
}

func (t totals) response() (float64, bool) { return t.msSum / float64(t.msN), t.msN > 0 }

// mean averages one value per monitor.
type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v float64, ok bool) {
	if ok {
		m.sum += v
		m.n++
	}
}

func (m mean) pct() *float32 {
	if m.n == 0 {
		return nil
	}
	return uptimePct(m.sum / float64(m.n))
}

// change is a difference in percentage points: unlike pct, a tiny one is 0.
func (m mean) change() *float32 {
	if m.n == 0 {
		return nil
	}
	v := roundPct(m.sum / float64(m.n))
	return &v
}

func (m mean) ms() *int {
	if m.n == 0 {
		return nil
	}
	v := int(math.Round(m.sum / float64(m.n)))
	return &v
}

type monitorTotals struct {
	id            int64
	name          string
	current, prev totals
	watched       bool // has data from the start of the previous window
}

// comparable tells whether the two windows of a monitor may be compared.
func (m monitorTotals) comparable() bool {
	_, current := m.current.uptime()
	_, previous := m.prev.uptime()
	return m.watched && current && previous
}

// average returns the mean of every monitor with a value in each window, and the mean change of
// the comparable ones, so that a new monitor does not move the change.
func average(ms []monitorTotals, value func(totals) (float64, bool)) (current, previous, change mean) {
	for _, m := range ms {
		c, okC := value(m.current)
		p, okP := value(m.prev)
		current.add(c, okC)
		previous.add(p, okP)
		change.add(c-p, okC && okP && m.comparable())
	}
	return current, previous, change
}

const day = 24 * time.Hour

// overviewRanges: bucket is the size of the rollup rows that are read, which must be kept for twice
// the length, and step that of a point, in UTC. The first of an odd number of points is the one
// that the window starts in.
var overviewRanges = map[OverviewRange]struct {
	length, bucket, step time.Duration
	points               int
}{
	OverviewRangeN24h: {day, 10 * time.Minute, time.Hour, 24},
	OverviewRangeN7d:  {7 * day, time.Hour, 6 * time.Hour, 29},
	OverviewRangeN30d: {30 * day, time.Hour, day, 31},
}

func (s *Server) GetOverview(ctx context.Context, req GetOverviewRequestObject) (GetOverviewResponseObject, error) {
	rng := OverviewRangeN24h
	if req.Params.Range != nil {
		rng = *req.Params.Range
	}
	out, err := overview(ctx, store.New(s.Store.R), rng, time.Now())
	if err != nil {
		return nil, err
	}
	return GetOverview200JSONResponse(out), nil
}

// overviewTotals reads the rollup with the given bucket size.
func overviewTotals(ctx context.Context, r *store.Queries, bucket time.Duration, p store.OverviewTotals10mParams) ([]store.OverviewTotals10mRow, error) {
	if bucket != time.Hour {
		return r.OverviewTotals10m(ctx, p)
	}
	hourly, err := r.OverviewTotals1h(ctx, store.OverviewTotals1hParams(p))
	rows := make([]store.OverviewTotals10mRow, len(hourly))
	for i, row := range hourly {
		rows[i] = store.OverviewTotals10mRow(row)
	}
	return rows, err
}

func overview(ctx context.Context, r *store.Queries, rng OverviewRange, now time.Time) (Overview, error) {
	w := overviewRanges[rng]
	since, split := floorMs(now.Add(-2*w.length), w.bucket), floorMs(now.Add(-w.length), w.bucket)
	rows, err := overviewTotals(ctx, r, w.bucket, store.OverviewTotals10mParams{
		Step: w.step.Milliseconds(), Split: split, Since: since,
	})
	if err != nil {
		return Overview{}, err
	}
	month, err := r.OverviewUptime1h(ctx, floorMs(now.Add(-30*day), time.Hour))
	if err != nil {
		return Overview{}, err
	}
	incidents, err := r.OverviewIncidents(ctx, now.Add(-2*w.length).UnixMilli())
	if err != nil {
		return Overview{}, err
	}

	step := w.step.Milliseconds()
	first := floorMs(now, w.step) - int64(w.points-1)*step
	uptime, response := make([]mean, w.points), make([]mean, w.points)
	dataFrom := int64(math.MaxInt64)
	var ms []monitorTotals
	for _, row := range rows { // ordered by monitor
		if len(ms) == 0 || ms[len(ms)-1].id != row.ID {
			ms = append(ms, monitorTotals{id: row.ID, name: row.Name, watched: row.FirstBucket < since+step})
		}
		m := &ms[len(ms)-1]
		if row.IsCurrent == 0 {
			m.prev.add(row)
			continue
		}
		m.current.add(row)
		dataFrom = min(dataFrom, row.FirstBucket)
		// The window can start before the first point, and a clock set back leaves later rows.
		if i := (row.Point - first) / step; row.Point >= first && i < int64(w.points) {
			var t totals
			t.add(row)
			uptime[i].add(t.uptime())
			response[i].add(t.response())
		}
	}

	out := Overview{Range: rng, BucketSeconds: int(w.step.Seconds()), Points: make([]OverviewPoint, w.points)}
	for i := range out.Points {
		start := first + int64(i)*step
		out.Points[i] = OverviewPoint{Time: time.UnixMilli(start).UTC(), Partial: start < split || start+step > now.UnixMilli(), Uptime: uptime[i].pct(), AvgResponseMs: response[i].ms()}
	}
	up, upPrev, upChange := average(ms, totals.uptime)
	resp, respPrev, respChange := average(ms, totals.response)
	out.Current = OverviewTotals{Uptime: up.pct(), AvgResponseMs: resp.ms()}
	out.Previous = OverviewTotals{Uptime: upPrev.pct(), AvgResponseMs: respPrev.ms()}
	out.Change = OverviewChange{Uptime: upChange.change(), AvgResponseMs: respChange.ms()}
	if dataFrom != math.MaxInt64 {
		t := time.UnixMilli(dataFrom).UTC()
		out.DataFrom = &t
	}
	comparable := map[int64]bool{}
	for _, m := range ms {
		if m.comparable() {
			comparable[m.id] = true
		}
	}
	out.addOutages(incidents, now, w.length, comparable)

	var up30 mean
	for _, t := range month {
		up30.add(totals{up: t.Up, down: t.Down}.uptime())
	}
	out.Uptime30d = up30.pct()

	slowest := -1.0
	for _, m := range ms {
		if v, ok := m.current.response(); ok && v > slowest {
			slowest = v
			out.Slowest = &OverviewSlowest{Id: m.id, Name: m.name, AvgResponseMs: int(math.Round(v))}
		}
	}
	return out, nil
}

// addOutages counts the incidents that were going on in the window and in each point, and those of
// the comparable monitors also in the window before. incidents holds every one since that began.
func (o *Overview) addOutages(incidents []store.OverviewIncidentsRow, now time.Time, length time.Duration, comparable map[int64]bool) {
	from, to := now.Add(-length).UnixMilli(), now.UnixMilli()
	step := int64(o.BucketSeconds) * 1000
	first := o.Points[0].Time.UnixMilli()
	monitors := map[int64]bool{}
	var pair OverviewOutageChange
	var longest int64
	for _, i := range incidents {
		if i.StartedAt < from && comparable[i.MonitorID] {
			pair.PreviousCount++
		}
		end := to
		if i.EndedAt != nil {
			end = *i.EndedAt
		}
		if end < from {
			continue
		}
		o.Outages.Count++
		if comparable[i.MonitorID] {
			pair.Count++
		}
		if i.EndedAt == nil {
			o.Outages.Ongoing++
		}
		monitors[i.MonitorID] = true
		start := max(i.StartedAt, from)
		longest = max(longest, end-start)
		if end < first { // only with 24h, whose window starts before the first point
			continue
		}
		last := int64(len(o.Points) - 1) // also for a start in the future, after the clock was set back
		for p := min(max(0, start-first)/step, last); p <= min((end-first)/step, last); p++ {
			o.Points[p].Outages++
		}
	}
	o.Outages.Monitors = len(monitors)
	if o.Outages.Count > 0 {
		longest /= 1000
		o.Outages.LongestSeconds = &longest
	}
	if len(comparable) > 0 {
		o.Outages.Comparable = &pair
	}
}
