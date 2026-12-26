package stats

import (
	"context"
	"encoding/json"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/monitor"
	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// dockerBeat tells each channel once that Docker is unreachable, and once that it is back. The
// table docker_outage holds the channels that were told, so it does not matter how often the
// runner repeats it, or whether Noct restarts in between.
func dockerBeat(ctx context.Context, q *store.Queries, b Beat) error {
	language, err := q.AlertLanguage(ctx)
	if err != nil {
		return err
	}
	if !b.DockerUpSince.IsZero() {
		told, err := q.EndDockerOutage(ctx)
		if err != nil {
			return err
		}
		for _, t := range told {
			down := max(0, b.DockerUpSince.UnixMilli()-t.Since) / 1000 // the clock may have been set back
			prev := string(monitor.Down)
			e := dockerEvent(notifyEvent(b, language, "docker.reachable", notify.Message(language, "docker.reachable", notify.Facts{})), monitor.Up)
			e.PreviousStatus, e.DowntimeSeconds = &prev, &down
			if err := enqueueTo(ctx, q, t.NotificationID, e); err != nil {
				return err
			}
		}
		return nil
	}
	if b.DockerDownSince.IsZero() {
		return nil
	}
	monitors, err := json.Marshal(b.DockerMonitors)
	if err != nil {
		return err
	}
	channels, err := q.AddDockerOutage(ctx, store.AddDockerOutageParams{
		Since: b.DockerDownSince.UnixMilli(), Now: b.Time.UnixMilli(), MonitorIds: string(monitors),
	})
	if err != nil || len(channels) == 0 {
		return err
	}
	f := notify.Facts{Affected: int64(len(b.DockerMonitors)), Reason: b.Message, Listed: b.DockerListed}
	e := dockerEvent(notifyEvent(b, language, "docker.unreachable", notify.Message(language, "docker.unreachable", f)), monitor.Down)
	for _, id := range channels {
		if err := enqueueTo(ctx, q, id, e); err != nil {
			return err
		}
	}
	return nil
}

// dockerEvent makes e about Docker itself, so it has no monitor id.
func dockerEvent(e notify.Event, status monitor.Status) notify.Event {
	e.Monitor, e.Status = notify.Monitor{Name: "Docker", Type: "docker"}, string(status)
	return e
}

func enqueueTo(ctx context.Context, q *store.Queries, notificationID int64, e notify.Event) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return q.EnqueueNotify(ctx, store.EnqueueNotifyParams{NotificationID: notificationID, Payload: string(payload), Now: time.Now().UnixMilli()})
}
