-- name: StartIncident :exec
-- A second change to down during an outage (the change between them was lost) is the same outage.
INSERT INTO incidents (monitor_id, started_at, cause, alerts_recorded) VALUES (?, ?, ?, 1)
ON CONFLICT DO NOTHING;

-- name: EndIncident :exec
-- max: the clock may have been set back since the start.
UPDATE incidents SET ended_at = max(started_at, CAST(sqlc.arg(at) AS INTEGER)), end_reason = sqlc.narg(reason)
WHERE monitor_id = sqlc.arg(monitor_id) AND ended_at IS NULL;

-- name: AddIncidentNotification :exec
-- Links a queued down alert to the monitor's ongoing incident.
INSERT OR REPLACE INTO incident_notifications (incident_id, notification_id, job_id, name, type)
SELECT i.id, n.id, j.id, n.name, n.type
FROM notify_jobs j JOIN notifications n ON n.id = j.notification_id
JOIN incidents i ON i.monitor_id = sqlc.arg(monitor_id) AND i.ended_at IS NULL
WHERE j.id = sqlc.arg(job_id);

-- name: SetIncidentNotificationOutcome :exec
-- No row for a job that is not a down alert.
UPDATE incident_notifications SET outcome = ? WHERE job_id = ?;

-- name: ListIncidents :many
-- The lists below return one page after the cursor (before_at, before_id). There is one query per
-- index, because SQLite plans a query once for all values of an optional filter. Rows of deleted
-- monitors wait for the purge job, so join. CROSS JOIN makes SQLite start from incidents.
SELECT i.id, i.monitor_id, m.name AS monitor_name, i.started_at, i.ended_at, i.end_reason, i.cause, i.alerts_recorded
FROM incidents i CROSS JOIN monitors m ON m.id = i.monitor_id
WHERE (CAST(@any_state AS INTEGER) = 1 OR i.ended_at IS NOT NULL)
    AND i.started_at <= @before_at AND (i.started_at < @before_at OR i.id < @before_id)
ORDER BY i.started_at DESC, i.id DESC LIMIT @max;

-- name: ListMonitorIncidents :many
SELECT i.id, i.monitor_id, m.name AS monitor_name, i.started_at, i.ended_at, i.end_reason, i.cause, i.alerts_recorded
FROM incidents i CROSS JOIN monitors m ON m.id = i.monitor_id
WHERE i.monitor_id = @monitor_id AND (CAST(@any_state AS INTEGER) = 1 OR i.ended_at IS NOT NULL)
    AND (i.ended_at IS NULL OR i.ended_at >= CAST(@since AS INTEGER))
    AND i.started_at <= @before_at AND (i.started_at < @before_at OR i.id < @before_id)
ORDER BY i.started_at DESC, i.id DESC LIMIT @max;

-- name: ListOngoingIncidents :many
-- A monitor has at most one, so sorting them is cheap.
SELECT i.id, i.monitor_id, m.name AS monitor_name, i.started_at, i.ended_at, i.end_reason, i.cause, i.alerts_recorded
FROM incidents i INDEXED BY incidents_ongoing CROSS JOIN monitors m ON m.id = i.monitor_id
WHERE i.ended_at IS NULL AND (CAST(@monitor_id AS INTEGER) = 0 OR i.monitor_id = @monitor_id)
    AND i.started_at <= @before_at AND (i.started_at < @before_at OR i.id < @before_id)
ORDER BY i.started_at DESC, i.id DESC LIMIT @max;

-- name: ListIncidentsSince :many
-- Those that were going on at or after since. By start time, the last page would read every older one.
SELECT i.id, i.monitor_id, m.name AS monitor_name, i.started_at, i.ended_at, i.end_reason, i.cause, i.alerts_recorded
FROM incidents i INDEXED BY incidents_ended CROSS JOIN monitors m ON m.id = i.monitor_id
WHERE (i.ended_at >= CAST(@since AS INTEGER) OR (CAST(@any_state AS INTEGER) = 1 AND i.ended_at IS NULL))
    AND i.started_at <= @before_at AND (i.started_at < @before_at OR i.id < @before_id)
ORDER BY i.started_at DESC, i.id DESC LIMIT @max;

-- name: OverviewIncidents :many
-- Every incident that was going on at or after since. Joins monitors as the lists above do.
SELECT i.monitor_id, i.started_at, i.ended_at
FROM incidents i INDEXED BY incidents_ended CROSS JOIN monitors m ON m.id = i.monitor_id
WHERE i.ended_at >= CAST(@since AS INTEGER) OR i.ended_at IS NULL;

-- name: ListIncidentNotifications :many
SELECT a.incident_id, a.notification_id, a.name, a.type,
    CAST(coalesce(a.outcome, CASE WHEN j.id IS NULL THEN 'failed' ELSE 'pending' END) AS TEXT) AS outcome
FROM incident_notifications a LEFT JOIN notify_jobs j ON j.id = a.job_id
WHERE a.incident_id IN (sqlc.slice(incident_ids))
ORDER BY a.incident_id, a.notification_id;
