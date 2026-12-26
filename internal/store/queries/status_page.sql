-- name: GetStatusPage :one
SELECT enabled, title, description, searchable FROM status_page;

-- name: UpdateStatusPage :exec
UPDATE status_page SET enabled = ?, title = ?, description = ?, searchable = ?;

-- name: ClearStatusPageEntries :exec
DELETE FROM status_page_entries;

-- name: AddStatusPageEntry :exec
INSERT INTO status_page_entries (monitor_id, position, display_name, group_name) VALUES (?, ?, ?, ?);

-- name: ListStatusPageEntries :many
-- What the public page is made of: of the monitor only its status and the tags, which say whether
-- a maintenance window covers it. last_change tells a first check from a retry. latest_check is
-- the result of the latest check, which need not change the status: one that could not tell
-- whether the service is up leaves it as it was.
SELECT e.monitor_id, e.display_name, e.group_name, m.status, m.tags,
    CAST(coalesce((
        SELECT c.status FROM status_changes c WHERE c.monitor_id = m.id ORDER BY c.time DESC LIMIT 1
    ), '') AS TEXT) AS last_change,
    CAST(coalesce((
        SELECT h.status FROM heartbeats_raw h WHERE h.monitor_id = m.id ORDER BY h.time DESC LIMIT 1
    ), '') AS TEXT) AS latest_check
FROM status_page_entries e JOIN monitors m ON m.id = e.monitor_id
ORDER BY e.position;

-- name: StatusPageDays :many
-- The UTC days, numbered from 1970, from first_day to last_day, on which a monitor has a
-- result. Not how many results: the page must not depend on that. One look into the index for
-- each day, and not at every result of the 90 days.
WITH RECURSIVE days AS (
    SELECT CAST(@first_day AS INTEGER) AS day
    UNION ALL
    SELECT n.day + 1 FROM days n WHERE n.day < CAST(@last_day AS INTEGER)
)
SELECT e.monitor_id, d.day
FROM status_page_entries e CROSS JOIN days d
WHERE EXISTS (
    SELECT 1 FROM heartbeats_1h h
    WHERE h.monitor_id = e.monitor_id AND h.bucket >= d.day * 86400000 AND h.bucket < (d.day + 1) * 86400000
);

-- name: StatusPageIncidents :many
-- Those of the monitors on the page that were going on at or after since, the ongoing ones
-- first, then the latest. From the entries, so that the outages of other monitors are not read.
SELECT i.monitor_id, i.started_at, i.ended_at
FROM status_page_entries e CROSS JOIN incidents i INDEXED BY incidents_monitor_started ON i.monitor_id = e.monitor_id
WHERE i.ended_at >= CAST(@since AS INTEGER) OR i.ended_at IS NULL
ORDER BY i.ended_at IS NOT NULL, i.started_at DESC, i.id DESC LIMIT @max;

-- name: StatusPageIncidentsBefore :many
-- The outages of a monitor that ended before the days of the page, those that ended last
-- first: the page may have to join them with one that began before its days. By their end,
-- because after one that ended too early to touch, none can touch.
-- The next ones are those before the last one read, by its end and id: the index gives them
-- without reading the others.
SELECT i.id, i.started_at, i.ended_at
FROM incidents i INDEXED BY incidents_monitor_ended
WHERE i.monitor_id = @monitor_id AND i.ended_at <= CAST(@ended AS INTEGER)
    AND (i.ended_at < CAST(@ended AS INTEGER) OR i.id < CAST(@id AS INTEGER))
ORDER BY i.ended_at DESC, i.id DESC LIMIT @max;
