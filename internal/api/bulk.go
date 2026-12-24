package api

import (
	"context"
	"database/sql"
	"errors"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// BulkMonitors never goes through updateMonitor: auto_containers and updated_at stay as they
// are, so the auto-monitor still looks after a monitor it created.
func (s *Server) BulkMonitors(ctx context.Context, req BulkMonitorsRequestObject) (BulkMonitorsResponseObject, error) {
	ctx = context.WithoutCancel(ctx) // a client that hangs up must not leave the batch half done
	in := *req.Body
	invalid := func(errs []fieldError) (BulkMonitorsResponseObject, error) {
		return BulkMonitors422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation(errs))}, nil
	}
	if (in.Action == Attach) != (in.NotificationIds != nil) {
		return invalid([]fieldError{{"notificationIds", "required for attach, not allowed for any other action"}})
	}

	res := BulkResult{Done: []int64{}, Failed: []BulkFailure{}}
	record := func(id int64, err error) {
		switch {
		case err == nil:
			res.Done = append(res.Done, id)
		case errors.Is(err, sql.ErrNoRows):
			res.Failed = append(res.Failed, BulkFailure{Id: id, Reason: BulkFailureReasonNotFound})
		default:
			s.Log.Error("bulk", "request_id", requestIDFrom(ctx), "action", in.Action, "monitor", id, "err", err)
			res.Failed = append(res.Failed, BulkFailure{Id: id, Reason: BulkFailureReasonError})
		}
	}

	switch in.Action {
	case Attach:
		errs, err := s.attach(ctx, in.Ids, *in.NotificationIds, record)
		if err != nil {
			return nil, err
		}
		if errs != nil {
			return invalid(errs)
		}
	case Delete:
		for _, id := range in.Ids {
			removed, err := s.removeMonitor(ctx, id)
			if err == nil && !removed {
				err = sql.ErrNoRows
			}
			record(id, err)
		}
		return BulkMonitors200JSONResponse(res), nil // each delete published its own event
	case Pause, Resume:
		apply := s.Runner.Pause
		if in.Action == Resume {
			apply = s.Runner.Resume
		}
		for _, id := range in.Ids { // one transaction each: the runner switches one monitor at a time
			record(id, s.applyExisting(ctx, id, apply))
		}
	case Pin, Unpin:
		var pinned int64
		if in.Action == Pin {
			pinned = 1
		}
		for _, id := range in.Ids {
			record(id, s.setPinned(ctx, id, pinned))
		}
	}
	s.publishMonitor(ctx, res.Done...)
	return BulkMonitors200JSONResponse(res), nil
}

// attach links every monitor to every notification in one transaction and calls record for
// each monitor. An unknown notification or an error leaves every link as it was.
func (s *Server) attach(ctx context.Context, ids, notificationIDs []int64, record func(int64, error)) (errs []fieldError, err error) {
	err = s.Store.Tx(ctx, func(q *store.Queries) error {
		notifs, err := q.ListNotificationRefs(ctx)
		if err != nil {
			return err
		}
		if errs = unknownNotifications(notificationIDs, notifs); errs != nil {
			return nil
		}
		for _, id := range ids {
			_, err := q.GetMonitor(ctx, id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			record(id, err)
			if err != nil {
				continue
			}
			for _, n := range notificationIDs {
				if err := q.AttachMonitorNotification(ctx, store.AttachMonitorNotificationParams{MonitorID: id, NotificationID: n}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return errs, err
}
