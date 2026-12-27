# API and metrics

[← Back to the README](../README.md)

- [API, metrics and automation](#api-metrics-and-automation)
- [Watching Noct itself](#watching-noct-itself)
  - [Metrics](#metrics)

## API, metrics and automation

**API keys.** Create a key in Settings and send it as `Authorization: Bearer noct_…`.
- The server stores only the key's SHA-256 hash and shows the key once.
- A revoked key stops working on its next request.
- Choose the access of a key when you create it; it cannot be changed later. In the API it is
  `scope` in `POST /api-keys`: `write` (full access, the default) or `read`. Keys from before
  scopes existed have full access.
- A read-only key can call `/metrics` and the `GET` operations of the API. Any request that
  would change something gets `403` with `"type": "urn:noct:read-only-key"`.
- These are hidden from a read-only key:
  - the token and the URL of a `push` monitor, because anyone who has one can report for it
  - the header values and the body of an `http` monitor, shown as `***`
  - everything in the URL of an `http` or `metric` monitor and of a webhook channel except the
    scheme, host and port
- Everything else is shown, for example keywords, expected DNS values, metric labels, check
  messages, the SMTP or ntfy username and the Telegram chat ID. Do not give a read-only key to someone
  who must not see your monitor settings.
- When a read-only key tries to change something, the log gets a `WARN` line with the ID of the
  key, at most one a minute for each key.
- A key with full access works for every operation that needs a login, except these, which need
  the browser session: change the password (`PUT /auth/password`), list, create and delete API
  keys (`/api-keys`), list containers (`GET /containers`) and read container logs
  (`GET /containers/logs`). A read-only key cannot use them either.

**Prometheus.** `/metrics` exposes the state of each monitor and of Noct itself; see
[the list of series](#metrics). It accepts only API keys. Use a read-only one, so that a leaked
Prometheus configuration cannot change your monitors:

```yaml
scrape_configs:
  - job_name: noct
    authorization: { credentials: noct_... } # a read-only key
    static_configs: [{ targets: ["SERVER:8080"] }]
```

Under a sub-path, add `metrics_path: /noct/metrics`.

**Request bodies.** Property names are case-sensitive: a name that differs from a real one only
in upper or lower case, or that is given twice, gets a `422` that names it.

**Live events.** `GET /api/v1/events` is a Server-Sent Events stream of heartbeats and
monitor changes, with a `ping` event every 25 seconds so that a client can notice a dead
connection. The web UI uses this same stream. A hidden browser tab pauses its live updates
after 30 seconds and catches up when you show it again. With more than four Noct tabs visible
at once, the extra ones update once a minute. "Checks are not running" in the header means that
Noct is not recording check results; it can take a few minutes to appear.

**Several monitors at once.** `POST /api/v1/monitors/bulk` takes up to 500 monitor `ids` and
an `action`: `pause`, `resume`, `pin`, `unpin`, `delete` or `attach`. `attach` also needs
`notificationIds` and adds those channels to the ones each monitor has:

```bash
curl -X POST https://status.example.com/api/v1/monitors/bulk \
  -H 'Authorization: Bearer noct_...' -H 'Content-Type: application/json' \
  -d '{"action": "attach", "ids": [1, 2, 3], "notificationIds": [1]}'
```

```json
{ "done": [1, 2], "failed": [{ "id": 3, "reason": "not_found" }] }
```

One monitor that fails does not stop the others, so check `failed` also when the answer is
`200`. `reason` is `not_found` or `error`; for `error` the log has the cause. Invalid input,
such as an unknown channel, is a `422` and changes nothing.

**Pins.** `PUT /api/v1/monitors/{id}/pin` pins a monitor and `DELETE` on the same address unpins
it. Both answer `204`, also when nothing had to change. `pinned` is in the answers of
`GET /api/v1/monitors` and `GET /api/v1/monitors/{id}`; `PUT /api/v1/monitors/{id}` does not
change it.

**Maintenance windows.** A read-only key can read them; every change needs full access.

| Request | |
|---|---|
| `GET /api/v1/maintenance` | All windows, with `state`, and the `current` and `next` time |
| `POST /api/v1/maintenance` | Creates one |
| `GET`, `PUT`, `DELETE /api/v1/maintenance/{id}` | Reads, changes or deletes one |
| `POST /api/v1/maintenance/{id}/end` | Ends it if it is active, and returns it |
| `POST /api/v1/maintenance/start` | Starts one now for up to 500 `monitorIds`, for `minutes` |

A deployment script can start maintenance, and end it when it is done:

```bash
id=$(curl -fsS -X POST https://status.example.com/api/v1/maintenance/start \
  -H 'Authorization: Bearer noct_...' -H 'Content-Type: application/json' \
  -d '{"monitorIds": [1, 2], "minutes": 30, "name": "Deploy"}' | jq .id)
./deploy.sh
curl -fsS -X POST -H 'Authorization: Bearer noct_...' \
  "https://status.example.com/api/v1/maintenance/$id/end"
```

```json
{
  "name": "Server updates",
  "target": { "type": "tag", "tag": "prod" },
  "schedule": {
    "type": "weekly",
    "days": ["sun"],
    "startTime": "02:00",
    "durationMinutes": 60,
    "timeZone": "Asia/Bangkok"
  }
}
```

`target.type` is `all`, `tag` or `monitors` (with `monitorIds`). `schedule.type` is `weekly`, or
`once` with `startsAt` and `endsAt`. `maintenance` in the answers of `GET /api/v1/monitors` and
`GET /api/v1/monitors/{id}` says which window a monitor is in, or which one comes next.

**Status page.** `GET` and `PUT /api/v1/status-page` read and replace the settings of the
[public status page](status-page.md#public-status-page):

```json
{
  "enabled": true,
  "title": "Service status",
  "description": "",
  "searchable": false,
  "entries": [{ "monitorId": 1, "displayName": "Online shop", "group": "Customers" }]
}
```

**Export and import.** `GET /api/v1/export` returns the file described under
[Move Noct to another machine](install.md#move-noct-to-another-machine). `?secrets=true` includes the
secrets and needs a key with full access. `POST /api/v1/import` takes the file:

```bash
curl -H 'Authorization: Bearer noct_...' -o noct.json 'https://old.example.com/api/v1/export?secrets=true'
curl -X POST 'https://new.example.com/api/v1/import?dryRun=true' \
  -H 'Authorization: Bearer noct_...' -H 'Content-Type: application/json' -d @noct.json
```

- `secrets=true` with a session cookie instead of an API key also needs the header
  `X-Requested-With: fetch`, as every write does.
- `dryRun=true` answers what would happen and writes nothing.
- The answer has `created` (counts), `skipped`, `failed` (with a `reason`), `needsSecrets` and
  `unlinked` (channels that could not be linked). One item that fails does not stop the others,
  so check `failed` also when the answer is `200`. A `422` means that the file itself is invalid
  and nothing was changed.
- Unknown fields in the file are ignored, but a field name in the wrong letter case is
  refused. A file with an unknown `noct.format` is refused.
- When `PUBLIC_URL` is https, both requests must arrive over https, as a login must.

**Recent changes.** `GET /api/v1/changes` lists the latest status changes of all monitors,
newest first. Filter with `since` and `status`, for example `?status=down` for outages.

**Incidents.** `GET /api/v1/incidents` lists [outages](alerts.md#incidents), newest first. Filter with
`monitorId`, `ongoing=true` or `ongoing=false`, and `from` and `to` (RFC 3339), which select
incidents that were going on in that time. A page has up to `limit` incidents (default 50, at
most 200). To get the next page, send its `nextCursor` as `cursor` with the same filters, until
`nextCursor` is null. Incidents that start meanwhile cause no duplicates and no gaps. This
prints all of them, one JSON object per line:

```bash
cursor=
while :; do
  page=$(curl -fsS -H 'Authorization: Bearer noct_...' \
    "https://status.example.com/api/v1/incidents?limit=200${cursor:+&cursor=$cursor}") || break
  printf '%s\n' "$page" | jq -c '.items[]'
  cursor=$(printf '%s\n' "$page" | jq -r '.nextCursor // empty')
  [ -n "$cursor" ] || break
done
```

`endReason` is `recovered`, `paused` or `edited` (the check settings changed). It is null while
the incident is ongoing, and when it ended before Noct recorded this.

`notified` lists the channels of the first down alert, not of reminders. An empty list means that the monitor had no
channel, and null that the incident is from before Noct recorded this.

**Overview.** `GET /api/v1/overview?range=24h` returns the uptime, average response time and
outages of all monitors together. `range` is `24h` (the default), `7d` or `30d`. Every monitor
weighs the same however often it is checked, and response time counts `http` monitors only.
- `current` counts every monitor with data in the range, each over the time it has data in, which
  starts at `dataFrom` for the oldest.
  `24h` reads 10-minute data and the others hourly data, and the window starts on an edge of
  those, so it covers up to 10 minutes or an hour more than the range.
- `previous` is the window of the same length before that. `change` is the difference, and counts
  only monitors with data in both windows that reaches back to the first `bucketSeconds` of
  `previous`, so it can differ from `current` minus `previous`. It is null for a monitor that is
  younger than that: 48 hours for `24h`, 60 days for `30d`.
- `points` has one entry per `bucketSeconds`, aligned to UTC: an hour for `24h`, 6 hours for `7d`
  and a day for `30d`. The last is the one in progress. For `7d` and `30d` the first counts only
  its part inside the window. `partial` marks both. For `24h` the start of the window can fall in
  no point. `current` weighs every monitor the same over the whole range, and a point only those
  with data in it, so `current` can be higher or lower than every point.
- `outages` counts the incidents that were going on at some time in the range, also those that
  started before it. `longestSeconds` counts only the time inside the range. `comparable` has the
  count in the range and in the window before, over the monitors that `change` counts.
- `uptime30d` is over 30 days whatever the range. It reads hourly data from a full hour, so it can
  differ slightly from a monitor's own page.
- `slowest` is the `http` monitor with the highest average in the range. The lowest id wins a tie.

**Health check.** `GET /api/v1/healthz` needs no login. It answers `200` while Noct works,
and `503` when it does not. The `detail` field of the `503` body gives the reason, and the
log has the cause:

| `detail` | Meaning |
|---|---|
| `database` | Noct cannot write to its database, for example because the disk is full. It tests this with a small write every 30 s. |
| `checks` | A check is more than 3 minutes overdue and no check of any monitor has completed in that time. Paused monitors do not count. |

A monitor that is down does not make Noct unhealthy. The web UI stays available during a
`503`.

`noct healthcheck` calls that URL on the local server. It exits with code 0 on `200`, and
otherwise with code 1 and the reason on stderr. It reads `ADDR` and `PUBLIC_URL` like the
server does, and `-addr` overrides `ADDR`. The image runs it every 30 s, and Docker marks the
container `unhealthy` after 3 failures in a row. Docker does not restart an unhealthy
container by itself. In a container, change the port with `ADDR` and not with an `-addr`
argument, which the health check does not see.

**Password reset.** Run the following on the host. It prints a new password and signs
out every session:

```bash
docker exec noct /noct reset-password admin
```

## Watching Noct itself

Noct cannot send an alert while it is stopped, or while its host or network is down. Let a
checker on another machine request this URL every minute:

```
https://noct.example.com/api/v1/healthz
```

Under a sub-path the prefix comes first: `https://example.com/noct/api/v1/healthz`.

| Answer | Meaning |
|---|---|
| `200` with `"status":"ok"` | The database accepts writes and checks are running. |
| `503` | Noct runs but does not work. `detail` says why; see **Health check** under [API, metrics and automation](#api-metrics-and-automation). |
| Anything else, or no answer | Noct, its database, the reverse proxy or the network has a problem. |

- Use the full path, and let the checker look for `"status":"ok"` if it can. Other paths,
  such as `/healthz`, answer `200` with the web UI even when Noct is unhealthy.
- Send `GET`. A `HEAD` request gets `405`.
- `200` does not mean that alerts arrive or that Docker answers. Use the metrics below for
  those.

### Metrics

`/metrics` has these series. Counters start at 0 each time Noct starts. The `noct_monitor_*`
series have the labels `id`, `name` and `type`.

| Series | Type | Meaning |
|---|---|---|
| `noct_build_info` | gauge | Always 1; the label `version` is the running version. |
| `noct_monitor_up` | gauge | 1 when the monitor's confirmed status is up, else 0. During maintenance it stays true to the checks: 0 while they fail. Absent while the latest check [could not reach Docker](docker.md#when-docker-is-unreachable). |
| `noct_monitor_maintenance` | gauge | 1 while the monitor is in a [maintenance window](alerts.md#maintenance-windows), else 0. Use `noct_monitor_up == 0 and noct_monitor_maintenance == 0` to alert only outside them. |
| `noct_monitor_status` | gauge | Always 1; the label `status` is the current status, or the last known one while Docker is unreachable. |
| `noct_monitor_response_ms` | gauge | Response time of the latest check in milliseconds. |
| `noct_monitor_uptime_24h_ratio` | gauge | Share of up checks over the last 24 hours, 0 to 1. |
| `noct_monitor_cert_expiry_timestamp_seconds` | gauge | When the TLS certificate expires, as a Unix time. |
| `noct_notifications_queued` | gauge | Notifications waiting to be sent, including those waiting for a retry. 0 when all are done. While the database refuses writes, a sent one stays counted. |
| `noct_notifications_total` | counter | Notifications finished, by `result`: `sent`, or `failed` when Noct gave up, normally after the last retry. The test button does not count. |
| `noct_database_writable` | gauge | 0 when `/api/v1/healthz` answers `503` with `database`, else 1. |
| `noct_heartbeat_write_failures_total` | counter | Failed attempts to write check results. Noct retries every second, so one outage counts many times. |
| `noct_docker_up` | gauge | 1 when the latest read of the container list worked, else 0. Noct reads it every minute. Absent without `DOCKER_HOST` and until the first read. |
| `noct_docker_request_failures_total` | counter | Failed Docker API requests: no connection, a timeout, an error status or an unreadable answer. A missing container does not count, nor does a log stream that breaks after it opened. Absent without `DOCKER_HOST`. |

Conditions worth an alert:

```
up{job="noct"} == 0                                         # for 5 minutes
noct_notifications_queued > 0                                # for 1 minute: a retry has failed too
increase(noct_notifications_total{result="failed"}[1h]) > 0  # an alert was lost
noct_database_writable == 0
noct_docker_up == 0                                          # for 5 minutes
```

Keep the first one: a scrape that fails or times out removes every Noct series, so the other
alerts cannot fire then.

Send these alerts by a route that does not go through Noct.
