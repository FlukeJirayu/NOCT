<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/static/brand/noct-full-dark.svg">
    <img src="web/static/brand/noct-full.svg" alt="Noct" width="180">
  </picture>
</p>

# Noct

Noct is a self-hosted uptime monitor. It is a single Go binary with the web UI embedded,
and it stores all its state in one SQLite file. It checks HTTP(S), TCP, ICMP ping, DNS,
push heartbeats from cron jobs, Docker containers, and the memory use of the host and
its containers. It shows the results on a live dashboard and sends alerts to Discord,
Telegram, email or a signed webhook.

> **Language:** the web UI is in Thai and English. It follows the browser's language until
> you pick one with the TH/EN button. Alert messages are in Thai only for now. This README
> and the API are in English.

- **Small footprint:** a 31 MB distroless image that runs as a non-root user, with about
  25 MB RSS at 100 monitors checked every 60 s.
- **No external services:** no database server, queue or cache. All state is in one
  data directory (see [Backup](#backup)).
- **API first:** every UI action goes through a documented REST API
  ([`api/openapi.yaml`](api/openapi.yaml)) that scripts can call with an API key.

## Contents

- [Quick start](#quick-start)
- [Configuration](#configuration)
- [Monitor types](#monitor-types)
- [How a check becomes an alert](#how-a-check-becomes-an-alert)
- [Docker integration](#docker-integration)
- [Memory readings](#memory-readings)
- [API, metrics and automation](#api-metrics-and-automation)
- [Security model](#security-model)
- [Architecture](#architecture)
- [Development](#development)
- [License](#license)

## Quick start

No image or binary is published yet, so you build Noct from source. That needs Docker
and the tools listed under [Development](#development).

```bash
git clone https://github.com/FlukeJirayu/NOCT.git
cd NOCT
```

Build the image, then run it with a named volume for the database:

```bash
make docker
docker run -d --name noct --restart unless-stopped \
  -p 8080:8080 -v noct-data:/data noct:dev
```

Open `http://SERVER:8080` and create the admin account. Setup asks for a setup token,
so that a stranger who reaches the page first cannot become the admin. Noct writes the
token to its log each time it starts with no user:

```bash
docker logs noct 2>&1 | grep setup_token
```

Setup works only once, while no user exists. A restart before setup makes a new token.

The image has a health check, so `docker ps` shows the container as `healthy` or
`unhealthy`. See **Health check** under
[API, metrics and automation](#api-metrics-and-automation).

Keep the volume. Without it, the database is lost when the container is removed. To use
a host directory (`-v /srv/noct:/data`) instead, give it to the image's user first:
`sudo chown 65532:65532 /srv/noct`.

To run without Docker, `make build` produces `bin/noct`. It keeps its data in `./data`
unless `DATA_DIR` is set.

`go install github.com/FlukeJirayu/NOCT/cmd/noct@latest` also works, but it builds
without the web UI and serves only the API. The UI is compiled from `web/` and embedded
by `make build`.

### Backup

`noct backup [-data DIR] <file>` writes a consistent copy of the database to a new file.
Noct can keep running. The command reads `DATA_DIR` like the server does and refuses to
overwrite an existing file.

```bash
f=noct-$(date +%Y%m%d-%H%M%S).db
docker exec noct /noct backup /tmp/$f
docker cp noct:/tmp/$f .
```

The copy in `/tmp` stays until the container is recreated. For scheduled backups, mount a
host directory that uid 65532 can write to, and write the file there instead. A backup
holds the same secrets as the database (see [Security model](#security-model)); Noct
creates it with mode `0600`.

You can also stop Noct and copy the whole data directory (`/data` in the container, the
`noct-data` volume above):

```bash
docker stop noct
docker cp noct:/data ./noct-backup
docker start noct
```

Do not copy `monitor.db` alone while Noct is running. The database uses SQLite's
write-ahead log, so recent writes live in `monitor.db-wal` until a checkpoint, and a
copy of the main file alone can miss them or be inconsistent.

#### Automatic backup before an upgrade

When a new version has to change the database schema, it first writes a backup to the data
directory and logs its path:

```
monitor-before-upgrade-schema-<N>.db
```

`<N>` is the schema version before the upgrade. If the backup cannot be written, for
example because the disk is full, Noct stops and does not upgrade the database. After a
successful upgrade only the newest of these backups is kept. It is in the same directory
as the database, so it does not replace backups that you store elsewhere.

#### Restore

Stop Noct, replace `monitor.db` with the backup, and delete `monitor.db-wal` and
`monitor.db-shm` if they exist. SQLite would otherwise apply the old log to the restored
file. With the image and volume above, for a backup `noct.db` in the current directory:

```bash
docker stop noct
docker run --rm -v noct-data:/data -v "$PWD":/backup busybox sh -c \
  'rm -f /data/monitor.db* && cp /backup/noct.db /data/monitor.db && chown 65532:65532 /data/monitor.db'
docker start noct
```

To go back to the version you ran before an upgrade, restore
`/data/monitor-before-upgrade-schema-<N>.db` in the same way, then start that version's
image. Changes made after the upgrade are lost.

A version of Noct does not open a database that a newer one has upgraded. It exits
without changing any file and logs this error:

```
database /data/monitor.db was written by a newer Noct version: its schema version is 9, but this version supports only up to 8; run the newer Noct version, or restore a backup made by this version
```

Run the newer version again, or restore a backup from before the upgrade.

## Configuration

All configuration is through environment variables. There is no config file.

| Variable | Default | Purpose |
|---|---|---|
| `PUBLIC_URL` | unset | The URL users open, e.g. `https://status.example.com`. Used to build push URLs. When it is `https`, it also sets the `Secure` cookie flag. Set it behind a reverse proxy. It may have a path, e.g. `https://example.com/noct`: see [Serving under a sub-path](#serving-under-a-sub-path). |
| `TRUSTED_PROXIES` | unset | Comma-separated IPs or CIDRs of proxies whose `X-Forwarded-For` header is trusted. The login rate limit uses that header. |
| `TZ` | `Asia/Bangkok` | Time zone for times in alert messages. |
| `ADDR` | `:8080` | Listen address. |
| `DATA_DIR` | `/data` in the image, `./data` otherwise | Directory of `monitor.db`. Noct creates the database with mode `0600`. |
| `DOCKER_HOST` | unset | Docker Engine API address: `tcp://host:port` or `unix:///path`. Turns on docker monitors, the Container page and memory readings per container. |
| `DOCKER_AUTO_MONITOR` | `false` | `true`: Noct creates a docker monitor for each new container and deletes it once the container is gone. `project`: one monitor per Compose project instead. See [Automatic monitors](#automatic-monitors). Needs `DOCKER_HOST`. |

Noct refuses to start if a value is invalid, for example a malformed `PUBLIC_URL` or
`DOCKER_AUTO_MONITOR=true` without `DOCKER_HOST`.

### Serving under a sub-path

To serve Noct at `https://example.com/noct`, set `PUBLIC_URL` to that URL and point the
reverse proxy's `/noct` at Noct. The proxy may strip the prefix or pass it through; Noct
accepts both. For Apache:

```apache
ProxyPass        /noct http://127.0.0.1:8080
ProxyPassReverse /noct http://127.0.0.1:8080
```

The session cookie is then limited to `/noct/`, so the browser does not send it to other
sites on the host. That is the only isolation a shared host gives: a page from another
site on the same host can still call Noct's API as a logged-in admin who opens it. Use a
host name of its own for Noct unless you trust everything else served from that host.

## Monitor types

| Type | Passes when | Notes |
|---|---|---|
| `http` | The status code is in the accepted list (default `200-299`) and the optional keyword is in the body (or absent, when inverted) | GET, HEAD or POST. Custom headers, up to 20 redirects, optional TLS verification skip. Alerts when the certificate has 21, 14 and 7 days left. |
| `tcp` | A connection opens within the timeout | |
| `ping` | ICMP echo replies arrive | Uses unprivileged ICMP sockets. See [Ping in containers](#ping-in-containers). |
| `dns` | The name resolves, and matches the expected value if one is set | A, AAAA, CNAME, MX, TXT and NS records. Optional custom resolver. |
| `push` | A signal arrives at `/api/v1/push/{token}` within the interval | For cron jobs and backups. `?status=down` marks the monitor down immediately. |
| `docker` | Every selected container is running, and its healthcheck (if any) is healthy | One container or a group of up to 50. See [Docker integration](#docker-integration). |
| `memory` | The host, or every selected container, uses less memory than the threshold | In percent or MB. See [Memory alerts](#memory-alerts). |

Every type has the same scheduling settings:

- Check interval: 20 s to 24 h.
- A separate retry interval while the monitor is pending.
- Timeout.
- Number of retries before the monitor counts as down.
- Re-alert every N checks while down.
- Invert: treat a passing check as a failure.

## How a check becomes an alert

A monitor's status comes from a small state machine:

```
pending ──(check passes)────────────────▶ up
pending ──(fails, retries exhausted)────▶ down
up      ──(fails)───────────────────────▶ pending, or down when retries = 0
down    ──(passes)──────────────────────▶ up
```

- **Alerts fire on confirmed changes only.** A confirmed change is up to down, or down
  to up. A flap that recovers within the retries sends nothing.
- **Counters survive a restart.** The retry count, the last confirmed status and the
  alert queue are stored, and the next check continues from them.
- **Delivery is queued and retried.** Each alert is delivered from a persistent queue.
  A failed send is retried three more times with backoff, so an outage of the chat
  service does not lose an alert.

Raw check results are kept for 7 days. 10-minute rollups are kept for 30 days and
1-hour rollups for a year. A background job purges expired rows in small batches, so
writes are never blocked for long. Purging 1 million rows holds the write lock for at
most about 11 ms at a time.

## Docker integration

With `DOCKER_HOST` set, Noct adds:

- **Monitor type `docker`.** It checks one container or a group of up to 50. It refers
  to containers by **name**, not id, so the monitor survives a redeploy. The check fails
  when any of its containers is:
  - stopped, missing or paused;
  - unhealthy, or its healthcheck is still starting;
  - restarted since the previous check, which catches crash loops fast enough to look
    "running" at every check.
- **Container page.** Lists every container with its state and health, grouped by Compose
  project or one by one. From there you can open a container's log, or create a monitor
  for one container or for a whole project.
- **Live log viewer.** The server streams the log over SSE. The viewer has a line
  filter, colours lines by log level and keeps up to 5000 lines. ANSI colour codes are
  stripped, and lines longer than 16 KiB are cut. The page of a docker monitor shows the
  logs of all its containers in one view, merged by time, with each container's name in
  its own colour.

A group is one monitor with one status and one alert. Its message names the containers
that failed, for example `2 of 5 down: shop-db-1: exited with code 1; …`. If a second
container fails while the group is already down, no new alert is sent. Use separate
monitors where each container needs its own alert.

Noct sends only `GET` requests to the Engine API. Even so, the raw Docker socket grants
full control of the host, so put a read-only socket proxy in front of Noct:

```yaml
services:
  docker-proxy:
    image: tecnativa/docker-socket-proxy
    environment: { CONTAINERS: 1 } # GET /containers/* only; POST stays off
    volumes: ["/var/run/docker.sock:/var/run/docker.sock:ro"]
  noct:
    image: noct:dev
    environment:
      DOCKER_HOST: tcp://docker-proxy:2375
      DOCKER_AUTO_MONITOR: "true"
    volumes: ["noct-data:/data"]
    ports: ["8080:8080"]
volumes: { noct-data: {} }
```

The proxy closes requests that are idle for 10 minutes. When that happens, Noct reopens
the log stream from just after the last line it saw, and ends the stream only when the
container has stopped.

### Automatic monitors

With `DOCKER_AUTO_MONITOR=true`, Noct reads the container list every minute. Each new
container gets a monitor with default settings, the tags `docker` and `auto`, and the
default alert channels.

- **First run.** Containers that already exist when the feature is first turned on are
  recorded, not monitored.
- **One-off jobs.** A container gets a monitor only after it has been running for 10
  minutes without a restart, so CI jobs and `docker run --rm` jobs are skipped.
- **Containers that are gone.** When a container no longer exists, Noct waits, then deletes
  its auto-created monitor and the monitor's history. The wait is 10 minutes for a monitor
  up to 1 hour old, which cleans up after short jobs, and 24 hours for an older one, so a
  service you take down for maintenance keeps its history. The monitor is down while Noct
  waits. A group loses only the containers that Noct added, and a group that Noct started
  is deleted when none are left; the wait depends on the age of the group's monitor. A
  container that is stopped but still exists stays down. If the container comes back, Docker
  cannot be reached, or Noct restarts, the wait starts over, so a monitor may stay longer
  but is never deleted early.
- **Your monitors stay.** Noct never deletes a monitor that you created, or takes out a
  container that you chose. Saving any edit to a monitor makes it and all its containers
  yours, so Noct no longer cleans it up. Pausing it does not.
- **Each name is handled once.** If you delete an auto-created monitor, it is not
  recreated, and a container that already has a monitor does not get a second one. After
  Noct deletes a monitor itself, a container that returns under that name counts as new.
- **Groups.** A new container of a Compose project joins the project's group monitor, if
  there is one. Groups that mix projects are left alone. With
  `DOCKER_AUTO_MONITOR=project`, Noct starts such a group, named after the project, for
  new containers of a project that has none. Containers outside Compose still get their
  own monitor.
- **Opt-out.** Give a container the label `noct.monitor=false` to keep it out.

## Memory readings

Every minute, Noct records how much memory the host uses and, with `DOCKER_HOST` set, how
much each running container uses. The Memory page shows the latest reading, history for up
to 30 days, the containers that use the most, and those that keep growing or use 80% or more
of their limit. Select up to four containers to compare them in one chart.

The same data is in the API:

- `GET /api/v1/memory` returns the latest reading: the host's used, cache, free and swap
  memory, and each container's use and limit, highest first.
- `GET /api/v1/memory/history` returns a series for charts, for the host or for up to 10
  containers.

How to read the numbers:

- **Host.** Used memory is `MemTotal - MemAvailable` from `/proc/meminfo`, so cache that the
  kernel can take back does not count. It describes the machine Noct runs on, needs Linux,
  and is `null` elsewhere. If `DOCKER_HOST` points to another machine, the containers are
  that machine's but the host figures are not.
- **Containers.** Used memory leaves out reclaimable page cache, as `docker stats` does.
- **Growth.** A container is marked as growing when its lowest use kept rising for at least
  a day since it started, by more than 50 MiB and 20%. It is a hint to look for a leak, not
  proof. Less than two days after a start, a normal daily rhythm can also trigger it.

One-minute readings are kept for 7 days, and 10-minute averages with their lowest and
highest value for 30 days.

### Memory alerts

A `memory` monitor turns these readings into alerts. It uses the same retries, repeated
alerts and notification channels as every other type. Create one from the Memory page or
the monitor form, and choose the host or up to 50 containers.

- **Percent** is of the host's memory, or of a container's own limit. A container without a
  limit is compared with the host's memory, so MB is usually the better unit for it.
- **No reading** also counts as down, for example when a selected container is stopped.
- Readings are one minute old at most. To ignore short peaks, raise the number of retries.

## API, metrics and automation

**API keys.** Create a key in Settings and send it as `Authorization: Bearer noct_…`.
- The server stores only the key's SHA-256 hash and shows the key once.
- A revoked key stops working on its next request.
- Keys cannot create keys, change the password or read container logs. Those actions
  need the browser session.

**Prometheus.** `/metrics` exposes per-monitor gauges: up, status, response time,
24-hour uptime ratio and certificate expiry. It accepts only API keys:

```yaml
scrape_configs:
  - job_name: noct
    authorization: { credentials: noct_... }
    static_configs: [{ targets: ["SERVER:8080"] }]
```

**Live events.** `GET /api/v1/events` is a Server-Sent Events stream of heartbeats and
monitor changes. The overview and the monitor list use this same stream.

**Recent changes.** `GET /api/v1/changes` lists the latest status changes of all monitors,
newest first. Filter with `since` and `status`, for example `?status=down` for outages.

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

## Security model

- **One admin.** Noct has a single admin user. The browser authenticates with an
  `HttpOnly`, `SameSite=Lax` session cookie.
- **CSRF protection.** Every cookie-authenticated write must carry the
  `X-Requested-With` header. Cross-site forms cannot set that header.
- **Setup token.** While no user exists, setup needs a random token that Noct writes to
  its log at startup and keeps only in memory. Wrong tokens count toward the login rate
  limit. `POST /api/v1/auth/setup` takes it as `setupToken`.
- **Login rate limit.** Failed logins are limited per client: a burst of 5, then 1 every
  12 s. A client is one IPv4 address or one IPv6 /64 network. A wrong current password on
  password change counts toward the same limit. Attempts still being checked count too, so
  a client can have at most 5 in progress.
- **Request limits.** API request bodies may be at most 1 MiB (`413` above that), and a
  request must arrive in full within 30 s.
- **Revocation.** Logout, password change and key revocation also close the SSE and log
  streams opened with that credential, not only future requests.
- **Secrets on disk.** Notification secrets (bot tokens, SMTP passwords, webhook keys)
  are stored in plaintext in `monitor.db`, so protect that file, which is created with
  mode `0600`. The API never returns secrets after they are saved.
- **Private targets are allowed.** Monitors may point at private and loopback addresses,
  since checking the LAN is the point of self-hosting. Anyone with the admin login can
  make the server probe its own network.

Changing or resetting the password does not revoke API keys. After a compromise, revoke
the keys as well.

### Ping in containers

Ping uses unprivileged ICMP (`SOCK_DGRAM`), so the image needs no `CAP_NET_RAW`. Docker
allows this by default through `net.ipv4.ping_group_range`. If the host has disabled
it, run the container with `--sysctl net.ipv4.ping_group_range="0 2147483647"`.

## Architecture

```
            ┌──────────── noct (one process) ────────────┐
 browser ──▶│ HTTP API (oapi-codegen, OpenAPI-validated) │
 scripts ──▶│   │                 ▲                       │
            │   ▼                 │ SSE                   │
            │ runner ──▶ checkers (http/tcp/ping/dns/     │
            │   │         docker) │                       │
            │   ▼                 │                       │
            │ state machine ──▶ stats writer ──▶ SQLite   │
            │                     │  (single writer, WAL) │
            │                     ▼                       │
            │               notify queue ──▶ Discord,     │
            │                                 Telegram,   │
            │                                 email,      │
            │                                 webhook     │
            └─────────────────────────────────────────────┘
```

- **Scheduling.** The scheduler spreads monitors over their interval with jitter. A pool
  of 50 workers runs the checks, and a panic in one check does not stop the loop.
- **Writes.** All writes go through one SQLite connection (WAL mode). The stats writer
  batches heartbeats and rollups into short transactions. Readers use a separate pool.
  If a transaction fails, the writer keeps up to 10,000 heartbeats in memory and retries
  every second. Until they are written, pausing, resuming or resetting a monitor fails.
- **Events after commit.** The writer publishes events only after the data is
  committed, so a client that refetches on an event reads the same state.
- **Generated code.** Code generation keeps the layers in step:
  - `sqlc` generates the queries from [`internal/store/queries`](internal/store/queries);
  - `oapi-codegen` generates the server interface from
    [`api/openapi.yaml`](api/openapi.yaml);
  - `openapi-typescript` generates the web client types from the same file.

| Path | Contents |
|---|---|
| `cmd/noct` | Entry point and the `reset-password`, `backup` and `healthcheck` commands |
| `internal/api` | HTTP handlers, auth and CSRF middleware, SSE, container endpoints |
| `internal/check` | One checker per monitor type |
| `internal/monitor` | Status state machine |
| `internal/runner`, `internal/scheduler` | Check scheduling and live monitor state |
| `internal/stats` | Heartbeat writer and rollups |
| `internal/notify` | Alert channels and the delivery queue |
| `internal/docker` | Read-only Docker Engine API client |
| `internal/memory` | Memory readings of the host and containers |
| `internal/purge` | Retention job |
| `internal/store` | SQLite access, migrations (goose) and generated queries |
| `web` | SvelteKit (Svelte 5) single-page app, Tailwind and shadcn-svelte |

## Development

Requirements: Go 1.26+, Node 26 and pnpm 11.

```bash
(cd web && pnpm install)   # once, and after web/pnpm-lock.yaml changes
make dev      # API on :8080 plus the Vite dev server
make gen      # regenerate sqlc, oapi-codegen and TypeScript types; commit the result
make build    # bin/noct with the web UI embedded (-tags embed)
make docker   # image noct:dev for this machine (ARCH=amd64 for another)
```

To change the API, edit `api/openapi.yaml`, run `make gen`, then implement the new
method on `internal/api.Server`. The build fails until every operation has a handler.

Checks, the same ones CI runs:

```bash
make lint     # go vet, golangci-lint (version pinned in the Makefile), pnpm lint
make test     # go test -race, pnpm check
PURGE_1M=1 go test -run Million ./internal/purge   # 1M-row purge benchmark
```

CI runs `make gen` and fails if that changes or adds a file. It then runs `make lint`,
`make test` and `make build`, and checks that the built image serves the API and the web
UI. The race detector needs cgo and a C compiler.

No release has been published yet. `.goreleaser.yaml` is prepared to build Linux, macOS
and Windows binaries (amd64 and arm64) and a multi-arch image once releases start.

## License

Noct is licensed under the [Apache License 2.0](LICENSE). You may use, modify and
distribute it, commercially or not, provided that you:

- keep the copyright notice, the license text and the [NOTICE](NOTICE) file;
- state which files you changed.

The license also grants a patent license from each contributor. That patent license
ends for anyone who sues over patents in this work. The software is provided "as is",
without warranty.
