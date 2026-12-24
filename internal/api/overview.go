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
}

// average returns the mean of every monitor with a current value, and the mean change of those
// that also have a previous one, so that adding a monitor does not move the change.
func average(ms []monitorTotals, value func(totals) (float64, bool)) (current, change mean) {
	for _, m := range ms {
		c, okC := value(m.current)
		p, okP := value(m.prev)
		current.add(c, okC)
		change.add(c-p, okC && okP)
	}
	return current, change
}

func (s *Server) GetOverview(ctx context.Context, _ GetOverviewRequestObject) (GetOverviewResponseObject, error) {
	out, err := overview(ctx, store.New(s.Store.R), time.Now())
	if err != nil {
		return nil, err
	}
	return GetOverview200JSONResponse(out), nil
}

func overview(ctx context.Context, r *store.Queries, now time.Time) (Overview, error) {
	const day = 24 * time.Hour
	rows, err := r.OverviewTotals10m(ctx, store.OverviewTotals10mParams{
		Split: floorMs(now.Add(-day), 10*time.Minute), Since: floorMs(now.Add(-2*day), 10*time.Minute),
	})
	if err != nil {
		return Overview{}, err
	}
	month, err := r.OverviewTotals1h(ctx, floorMs(now.Add(-30*day), time.Hour))
	if err != nil {
		return Overview{}, err
	}

	hourMs := time.Hour.Milliseconds()
	first := floorMs(now, time.Hour) - 23*hourMs
	var uptime, response [24]mean
	var ms []monitorTotals
	for _, row := range rows { // ordered by monitor
		if len(ms) == 0 || ms[len(ms)-1].id != row.ID {
			ms = append(ms, monitorTotals{id: row.ID, name: row.Name})
		}
		m := &ms[len(ms)-1]
		if row.IsCurrent == 0 {
			m.prev.add(row)
			continue
		}
		m.current.add(row)
		// The window starts before the first point, and a clock set back leaves later hours.
		if i := (row.Hour - first) / hourMs; row.Hour >= first && i < 24 {
			var t totals
			t.add(row)
			uptime[i].add(t.uptime())
			response[i].add(t.response())
		}
	}

	out := Overview{Points: make([]OverviewPoint, 24)}
	for i := range out.Points {
		out.Points[i] = OverviewPoint{Time: time.UnixMilli(first + int64(i)*hourMs).UTC(), Uptime: uptime[i].pct(), AvgResponseMs: response[i].ms()}
	}
	up, upChange := average(ms, totals.uptime)
	resp, respChange := average(ms, totals.response)
	out.Current = OverviewTotals{Uptime: up.pct(), AvgResponseMs: resp.ms()}
	out.Change = OverviewChange{Uptime: upChange.change(), AvgResponseMs: respChange.ms()}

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
