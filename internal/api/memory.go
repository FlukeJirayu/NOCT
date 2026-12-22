package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/memory"
	"github.com/FlukeJirayu/NOCT/internal/purge"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const maxRawMemoryRange = 24 * time.Hour // 1440 points per series

func (s *Server) GetMemory(ctx context.Context, _ GetMemoryRequestObject) (GetMemoryResponseObject, error) {
	snap := s.Memory.Latest()
	out := GetMemory200JSONResponse{Docker: GetMemory200JSONResponseBodyDockerOk, Containers: make([]ContainerMemory, 0, len(snap.Containers))}
	switch {
	case s.Docker == nil:
		out.Docker = GetMemory200JSONResponseBodyDockerOff
	case snap.DockerErr != nil:
		out.Docker = GetMemory200JSONResponseBodyDockerError
	}
	if !snap.Time.IsZero() {
		t := snap.Time.UTC()
		out.SampledAt = &t
	}
	if h := snap.Host; h != nil {
		out.Host = &HostMemory{TotalBytes: h.Total, UsedBytes: h.Used, CacheBytes: h.Cache, FreeBytes: h.Free, SwapTotalBytes: h.SwapTotal, SwapUsedBytes: h.SwapUse}
	}
	if len(snap.Containers) == 0 {
		return out, nil
	}
	rows, err := store.New(s.Store.R).ListMemoryMinimums(ctx, floorMs(snap.Time.Add(-memory.MaxGrowthWindow), time.Hour))
	if err != nil {
		return nil, err
	}
	mins := map[string][]memory.Minimum{}
	for _, r := range rows {
		mins[r.Name] = append(mins[r.Name], memory.Minimum{Hour: time.UnixMilli(r.Hour), Bytes: r.MinBytes})
	}
	for _, c := range snap.Containers {
		item := ContainerMemory{Name: c.Name, Project: c.Project, UsedBytes: c.Used, StartedAt: c.StartedAt.UTC()}
		if c.Limit > 0 {
			item.LimitBytes = &c.Limit
		}
		if g := memory.GrowthOf(mins[c.Name], c.StartedAt, snap.Time); g != nil {
			item.Growth = &MemoryGrowth{Since: g.Since.UTC(), Bytes: g.Bytes, BytesPerDay: g.BytesPerDay}
		}
		out.Containers = append(out.Containers, item)
	}
	slices.SortStableFunc(out.Containers, func(a, b ContainerMemory) int { return cmp.Compare(b.UsedBytes, a.UsedBytes) })
	return out, nil
}

func (s *Server) GetMemoryHistory(ctx context.Context, req GetMemoryHistoryRequestObject) (GetMemoryHistoryResponseObject, error) {
	p := req.Params
	res, now := GetMemoryHistoryParamsResolutionN10m, time.Now()
	if p.Resolution != nil {
		res = *p.Resolution
	}
	to := now
	if p.To != nil {
		to = *p.To
	}
	kept := purge.Retention.TenMin
	if res == GetMemoryHistoryParamsResolutionRaw {
		kept = purge.Retention.Raw
	}
	invalid := func(msg string) (GetMemoryHistoryResponseObject, error) {
		return GetMemoryHistory422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: "from", Message: msg}}))}, nil
	}
	switch {
	case !p.From.Before(to):
		return invalid("must be before to")
	case p.From.Before(now.Add(-kept - retentionSlack)):
		return invalid("older than the " + string(res) + " retention")
	case res == GetMemoryHistoryParamsResolutionRaw && to.Sub(p.From) > maxRawMemoryRange+retentionSlack:
		return invalid("raw covers at most 24 hours; use a coarser resolution")
	}
	names := []string{memory.HostSeries}
	if p.Name != nil && len(*p.Name) > 0 {
		names = *p.Name
	}
	out := GetMemoryHistory200JSONResponse{Resolution: GetMemoryHistory200JSONResponseBodyResolution(res)}
	for _, name := range names {
		points, err := s.memoryPoints(ctx, name, res, p.From, to)
		if err != nil {
			return nil, err
		}
		out.Series = append(out.Series, struct {
			// Name Empty for the host
			Name string `json:"name"`

			// Points Oldest first
			Points []MemoryPoint `json:"points"`
		}{name, points})
	}
	return out, nil
}

func (s *Server) memoryPoints(ctx context.Context, name string, res GetMemoryHistoryParamsResolution, from, to time.Time) ([]MemoryPoint, error) {
	r := store.New(s.Store.R)
	points := []MemoryPoint{}
	id, err := r.GetMemorySeries(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return points, nil
	}
	if err != nil {
		return nil, err
	}
	add := func(ms int64, used float64, peak int64) {
		points = append(points, MemoryPoint{Time: time.UnixMilli(ms).UTC(), UsedBytes: int64(math.Round(used)), MaxBytes: peak})
	}
	end := to.UnixMilli()
	switch res {
	case GetMemoryHistoryParamsResolutionRaw:
		rows, err := r.ListMemoryRaw(ctx, store.ListMemoryRawParams{SeriesID: id, Time: from.UnixMilli(), Time_2: end})
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			add(x.Time, float64(x.UsedBytes), x.UsedBytes)
		}
	case GetMemoryHistoryParamsResolutionN10m:
		rows, err := r.ListMemory10m(ctx, store.ListMemory10mParams{SeriesID: id, Bucket: floorMs(from, 10*time.Minute), Bucket_2: end})
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			add(x.Bucket, x.AvgBytes, x.MaxBytes)
		}
	case GetMemoryHistoryParamsResolutionN1h:
		rows, err := r.ListMemory1h(ctx, store.ListMemory1hParams{SeriesID: id, Bucket: floorMs(from, time.Hour), Bucket_2: end})
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			add(x.Hour, x.AvgBytes, x.MaxBytes)
		}
	}
	return points, nil
}
