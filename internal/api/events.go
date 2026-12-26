package api

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/stats"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

var publishMu sync.Mutex

// SSE event names.
const (
	eventHeartbeat      = "heartbeat"
	eventMonitorUpdated = "monitor.updated"
	eventMonitorDeleted = "monitor.deleted"
)

// PublishBeats is the writer's onCommit hook: events go out only after the data is in the
// DB, so a client that refetches on the event sees the same state.
func (s *Server) PublishBeats(beats []stats.Beat) {
	for _, b := range beats {
		if b.StatusOnly {
			s.publishMonitor(context.Background(), b.MonitorID)
			continue
		}
		if b.MonitorID == 0 || b.Probe { // about Docker, not a heartbeat
			continue
		}
		// Millisecond time, as stored and as GET /monitors returns it, so clients can compare.
		e := HeartbeatEvent{MonitorId: b.MonitorID, Time: time.UnixMilli(b.Time.UnixMilli()).UTC(), Status: MonitorStatus(b.Status), ResponseMs: b.ResponseMs}
		if b.Message != "" {
			msg := b.Message
			e.Message = &msg
		}
		s.Hub.Publish(eventHeartbeat, e)
		if b.StatusChanged {
			s.publishMonitor(context.Background(), b.MonitorID)
		}
	}
}

// PublishMonitors is the runner's OnMaintenance hook: the row says whether the monitor is in
// maintenance, also when its status stays the same.
func (s *Server) PublishMonitors(ids []int64) { s.publishMonitor(context.Background(), ids...) }

// publishMonitor sends the current dashboard row of each monitor. Errors only cost a stale
// row until the client's next refetch, so they are logged.
func (s *Server) publishMonitor(ctx context.Context, ids ...int64) {
	// Read and publish under one lock so a handler and the writer cannot send rows out of order.
	publishMu.Lock()
	defer publishMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	rows := make([]store.Monitor, 0, len(ids))
	for _, id := range ids {
		row, err := store.New(s.Store.R).GetMonitor(ctx, id)
		if err != nil {
			s.Log.Warn("publish monitor", "monitor", id, "err", err)
			continue
		}
		rows = append(rows, row)
	}
	items, err := s.summaries(ctx, rows)
	if err != nil {
		s.Log.Warn("publish monitor", "monitors", ids, "err", err)
		return
	}
	for _, item := range items {
		s.Hub.PublishMasked(eventMonitorUpdated, MonitorUpdatedEvent{Monitor: item}, MonitorUpdatedEvent{Monitor: maskSummary(item)})
	}
}

// StreamEvents is never reached: NewHandler routes GET /events to the hub before the
// strict handler, which would buffer the stream. It exists to satisfy the interface.
func (s *Server) StreamEvents(context.Context, StreamEventsRequestObject) (StreamEventsResponseObject, error) {
	return nil, errors.New("GET /events is served by the realtime hub")
}
