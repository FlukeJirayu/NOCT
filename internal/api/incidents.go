package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/store"
)

// The cursor is the start and id of the last incident of the page before.
func encodeCursor(at, id int64) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d:%d", at, id))
}

func decodeCursor(c string) (at, id int64, ok bool) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(string(b), "%d:%d", &at, &id); err != nil {
		return 0, 0, false
	}
	return at, id, encodeCursor(at, id) == c // Sscanf ignores what follows
}

func (s *Server) ListIncidents(ctx context.Context, req ListIncidentsRequestObject) (ListIncidentsResponseObject, error) {
	invalid := func(field, msg string) (ListIncidentsResponseObject, error) {
		return ListIncidents422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: field, Message: msg}}))}, nil
	}
	in, limit, now := req.Params, 50, time.Now()
	p := store.ListIncidentsParams{BeforeAt: math.MaxInt64, BeforeID: math.MaxInt64, Until: math.MaxInt64, MonitorID: val(in.MonitorId)}
	if in.Cursor != nil {
		var ok bool
		if p.BeforeAt, p.BeforeID, ok = decodeCursor(*in.Cursor); !ok {
			return invalid("cursor", "not a cursor from this list")
		}
	}
	if in.Ongoing != nil {
		p.State = "ended"
		if *in.Ongoing {
			p.State = "ongoing"
		}
	}
	if in.From != nil {
		p.Since = in.From.UnixMilli()
	}
	if in.To != nil {
		p.Until = in.To.UnixMilli()
	}
	if in.From != nil && in.To != nil && !in.From.Before(*in.To) {
		return invalid("from", "must be before to")
	}
	if in.Limit != nil {
		limit = *in.Limit
	}
	p.Max = int64(limit) + 1 // one extra row tells whether there is a next page

	r := store.New(s.Store.R)
	rows, err := r.ListIncidents(ctx, p)
	if err != nil {
		return nil, err
	}
	out := ListIncidents200JSONResponse{}
	if len(rows) > limit {
		rows = rows[:limit]
		c := encodeCursor(rows[limit-1].StartedAt, rows[limit-1].ID)
		out.NextCursor = &c
	}
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	channels, err := r.ListIncidentNotifications(ctx, ids)
	if err != nil {
		return nil, err
	}
	notified := map[int64][]IncidentNotification{}
	for _, c := range channels {
		notified[c.IncidentID] = append(notified[c.IncidentID], IncidentNotification{
			Id: c.NotificationID, Name: c.Name, Type: NotificationType(c.Type), Outcome: IncidentNotificationOutcome(c.Outcome),
		})
	}
	out.Items = make([]Incident, len(rows))
	for i, row := range rows {
		item := Incident{Id: row.ID, StartedAt: time.UnixMilli(row.StartedAt).UTC(), Ongoing: row.EndedAt == nil, Cause: row.Cause}
		item.Monitor.Id, item.Monitor.Name = row.MonitorID, row.MonitorName
		end := now.UnixMilli()
		if row.EndedAt != nil {
			end = *row.EndedAt
			t := time.UnixMilli(end).UTC()
			item.EndedAt = &t
		}
		item.DurationSeconds = max(0, end-row.StartedAt) / 1000
		if row.AlertsRecorded != 0 {
			list := append([]IncidentNotification{}, notified[row.ID]...)
			item.Notified = &list
		}
		out.Items[i] = item
	}
	return out, nil
}
