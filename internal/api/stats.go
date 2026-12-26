package api

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/purge"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// Retention per resolution. A request reaching further back gets 422.
var retention = map[ListHeartbeatsParamsResolution]time.Duration{
	ListHeartbeatsParamsResolutionRaw: purge.Retention.Raw, ListHeartbeatsParamsResolutionN10m: purge.Retention.TenMin, ListHeartbeatsParamsResolutionN1h: purge.Retention.Hour,
}

// retentionSlack absorbs clock skew and the time between the frontend computing `from`
// and the request arriving.
const retentionSlack = 10 * time.Minute

func pct(up, down int64) *float32 {
	if up+down == 0 {
		return nil
	}
	return uptimePct(float64(up) / float64(up+down))
}

// uptimePct never rounds away a failure or a success: 100 means none failed, 0 none succeeded.
func uptimePct(r float64) *float32 {
	v := roundPct(r)
	switch {
	case r < 1 && v == 100:
		v = 99.99
	case r > 0 && v == 0:
		v = 0.01
	}
	return &v
}

func roundPct(r float64) float32 {
	return float32(math.Round(r*10000)/100 + 0) // + 0 turns -0 into 0
}

func floorMs(t time.Time, d time.Duration) int64 {
	ms := t.UnixMilli()
	return ms - ms%d.Milliseconds()
}

func (s *Server) GetMonitorStats(ctx context.Context, req GetMonitorStatsRequestObject) (GetMonitorStatsResponseObject, error) {
	r := store.New(s.Store.R)
	m, err := r.GetMonitor(ctx, req.MonitorId)
	if errors.Is(err, sql.ErrNoRows) {
		return GetMonitorStats404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	since10m := func(d time.Duration) (store.MonitorTotals10mSinceRow, error) {
		return r.MonitorTotals10mSince(ctx, store.MonitorTotals10mSinceParams{MonitorID: m.ID, Bucket: floorMs(now.Add(-d), 10*time.Minute)})
	}
	var out MonitorStats
	day, err := since10m(24 * time.Hour)
	if err != nil {
		return nil, err
	}
	out.Uptime24h = pct(day.Up, day.Down)
	if day.MsN > 0 {
		v := int(math.Round(day.MsSum / float64(day.MsN)))
		out.AvgResponseMs24h = &v
	}
	for _, w := range []struct {
		d   time.Duration
		dst **float32
	}{{7 * 24 * time.Hour, &out.Uptime7d}, {30 * 24 * time.Hour, &out.Uptime30d}} {
		t, err := since10m(w.d)
		if err != nil {
			return nil, err
		}
		*w.dst = pct(t.Up, t.Down)
	}
	year, err := r.MonitorTotals1hSince(ctx, store.MonitorTotals1hSinceParams{MonitorID: m.ID, Bucket: floorMs(now.AddDate(-1, 0, 0), time.Hour)})
	if err != nil {
		return nil, err
	}
	out.Uptime1y = pct(year.Up, year.Down)
	if m.CertExpiresAt != nil {
		t := time.UnixMilli(*m.CertExpiresAt).UTC()
		out.CertExpiresAt = &t
	}
	out.CertIssuer = m.CertIssuer
	return GetMonitorStats200JSONResponse(out), nil
}

func ptrInt(v *int64) *int {
	if v == nil {
		return nil
	}
	i := int(*v)
	return &i
}

// rollupPoint turns a 10m or 1h bucket into a chart point: status is the worst in the
// bucket (down > maintenance > unknown > up), responseMs the average of up checks.
func rollupPoint(bucket, up, down, maint, unknown int64, avg *float64, minMs, maxMs *int64) HeartbeatPoint {
	st := Up
	switch {
	case down > 0:
		st = Down
	case maint > 0:
		st = Maintenance
	case unknown > 0:
		st = Unknown
	}
	var ms *int
	if avg != nil {
		v := int(math.Round(*avg))
		ms = &v
	}
	u, d, mt, un := int(up), int(down), int(maint), int(unknown)
	return HeartbeatPoint{Time: time.UnixMilli(bucket).UTC(), Status: st, ResponseMs: ms, MinResponseMs: ptrInt(minMs), MaxResponseMs: ptrInt(maxMs),
		UpCount: &u, DownCount: &d, MaintenanceCount: &mt, UnknownCount: &un}
}

func (s *Server) ListHeartbeats(ctx context.Context, req ListHeartbeatsRequestObject) (ListHeartbeatsResponseObject, error) {
	r := store.New(s.Store.R)
	if _, err := r.GetMonitor(ctx, req.MonitorId); errors.Is(err, sql.ErrNoRows) {
		return ListHeartbeats404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	} else if err != nil {
		return nil, err
	}
	p := req.Params
	res, limit, now := ListHeartbeatsParamsResolutionN10m, 1440, time.Now()
	if p.Resolution != nil {
		res = *p.Resolution
	}
	if p.Limit != nil {
		limit = *p.Limit
	}
	to := now
	if p.To != nil {
		to = *p.To
	}
	invalid := func(field, msg string) (ListHeartbeatsResponseObject, error) {
		return ListHeartbeats422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: field, Message: msg}}))}, nil
	}
	if !p.From.Before(to) {
		return invalid("from", "must be before to")
	}
	if p.From.Before(now.Add(-retention[res] - retentionSlack)) {
		return invalid("from", "older than the "+string(res)+" retention; use a coarser resolution")
	}
	// One extra row tells whether the range holds more than limit points.
	q := int64(limit) + 1
	var items []HeartbeatPoint
	switch res {
	case ListHeartbeatsParamsResolutionRaw:
		rows, err := r.ListRawHeartbeats(ctx, store.ListRawHeartbeatsParams{MonitorID: req.MonitorId, Time: p.From.UnixMilli(), Time_2: to.UnixMilli(), Limit: q})
		if err != nil {
			return nil, err
		}
		for _, h := range rows {
			items = append(items, HeartbeatPoint{Time: time.UnixMilli(h.Time).UTC(), Status: MonitorStatus(h.Status), ResponseMs: ptrInt(h.ResponseMs), Message: h.Message})
		}
	case ListHeartbeatsParamsResolutionN10m:
		rows, err := r.ListRollup10m(ctx, store.ListRollup10mParams{MonitorID: req.MonitorId, Bucket: floorMs(p.From, 10*time.Minute), Bucket_2: to.UnixMilli(), Limit: q})
		if err != nil {
			return nil, err
		}
		for _, h := range rows {
			items = append(items, rollupPoint(h.Bucket, h.Up, h.Down, h.Maintenance, h.Unknown, h.AvgMs, h.MinMs, h.MaxMs))
		}
	case ListHeartbeatsParamsResolutionN1h:
		rows, err := r.ListRollup1h(ctx, store.ListRollup1hParams{MonitorID: req.MonitorId, Bucket: floorMs(p.From, time.Hour), Bucket_2: to.UnixMilli(), Limit: q})
		if err != nil {
			return nil, err
		}
		for _, h := range rows {
			items = append(items, rollupPoint(h.Bucket, h.Up, h.Down, h.Maintenance, h.Unknown, h.AvgMs, h.MinMs, h.MaxMs))
		}
	}
	if len(items) > limit {
		return invalid("limit", "range holds more points than limit; raise limit or use a coarser resolution")
	}
	if items == nil {
		items = []HeartbeatPoint{}
	}
	return ListHeartbeats200JSONResponse{Resolution: ListHeartbeats200JSONResponseBodyResolution(res), Items: items}, nil
}

func (s *Server) ListStatusChanges(ctx context.Context, req ListStatusChangesRequestObject) (ListStatusChangesResponseObject, error) {
	r := store.New(s.Store.R)
	if _, err := r.GetMonitor(ctx, req.MonitorId); errors.Is(err, sql.ErrNoRows) {
		return ListStatusChanges404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(notFound())}, nil
	} else if err != nil {
		return nil, err
	}
	limit := 50
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	before := int64(math.MaxInt64)
	if req.Params.Before != nil {
		before = req.Params.Before.UnixMilli()
	}
	// shortcut: the cursor is a time, so two changes in the same millisecond across a page
	// boundary lose one; add a rowid tiebreak if that is ever seen.
	rows, err := r.ListStatusChanges(ctx, store.ListStatusChangesParams{MonitorID: req.MonitorId, Time: before, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	out := ListStatusChanges200JSONResponse{Items: make([]StatusChange, len(rows))}
	for i, c := range rows {
		out.Items[i] = StatusChange{Time: time.UnixMilli(c.Time).UTC(), Status: MonitorStatus(c.Status), PreviousStatus: (*MonitorStatus)(c.PreviousStatus), Message: c.Message}
	}
	if len(rows) == limit {
		t := out.Items[len(rows)-1].Time
		out.NextBefore = &t
	}
	return out, nil
}

func (s *Server) ListRecentChanges(ctx context.Context, req ListRecentChangesRequestObject) (ListRecentChangesResponseObject, error) {
	p := store.ListRecentChangesParams{Max: 50}
	if req.Params.Since != nil {
		p.Since = req.Params.Since.UnixMilli()
	}
	if req.Params.Status != nil {
		p.Status = string(*req.Params.Status)
	}
	if req.Params.Limit != nil {
		p.Max = int64(*req.Params.Limit)
	}
	rows, err := store.New(s.Store.R).ListRecentChanges(ctx, p)
	if err != nil {
		return nil, err
	}
	out := ListRecentChanges200JSONResponse{Items: make([]RecentChange, len(rows))}
	for i, c := range rows {
		out.Items[i] = RecentChange{
			MonitorId: c.MonitorID, MonitorName: c.MonitorName,
			Time: time.UnixMilli(c.Time).UTC(), Status: MonitorStatus(c.Status), PreviousStatus: (*MonitorStatus)(c.PreviousStatus), Message: c.Message,
		}
	}
	return out, nil
}
