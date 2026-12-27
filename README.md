<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/static/brand/noct-full-dark.svg">
    <img src="web/static/brand/noct-full.svg" alt="Noct" width="180">
  </picture>
</p>

# Noct

Noct is a self-hosted uptime monitor. It is a single Go binary with the web UI embedded,
and it stores all its state in one SQLite file. It checks HTTP(S), TCP, ICMP ping, DNS,
push heartbeats from cron jobs, Docker containers, the memory use of the host and its
containers, disk space, and metrics from Prometheus exporters, such as a GPU's temperature.
It shows the results on a live dashboard and sends alerts to Discord, Telegram, ntfy, email
or a signed webhook.

> **Language:** the web UI is in Thai and English. It follows the browser's language until
> you pick one with the TH/EN button. **Alert messages have their own setting**: English in a
> new installation, Thai in one from before the setting existed. See
> [Language of alerts](#language-of-alerts). This README and the API are in English.

- **Small footprint:** a 31 MB distroless image that runs as a non-root user, with about
  25 MB RSS at 100 monitors checked every 60 s.
- **No external services:** no database server, queue or cache. All state is in one
  data directory (see [Backup](#backup)).
- **API first:** every UI action goes through a documented REST API
  ([`api/openapi.yaml`](api/openapi.yaml)). Scripts can call it with an API key, except for
  [a few operations](#api-metrics-and-automation) that need the browser session.

## Contents

- [Quick start](#quick-start)
- [Upgrade](#upgrade)
- [Roll back](#roll-back)
- [Backup](#backup)
- [Move Noct to another machine](#move-noct-to-another-machine)
- [Configuration](#configuration)
- [Monitor types](#monitor-types)
- [How a check becomes an alert](#how-a-check-becomes-an-alert)
- [Maintenance windows](#maintenance-windows)
- [Public status page](#public-status-page)
- [Docker integration](#docker-integration)
- [Memory readings](#memory-readings)
- [Disk monitors](#disk-monitors)
- [Metric monitors](#metric-monitors)
- [Domain expiry](#domain-expiry)
- [API, metrics and automation](#api-metrics-and-automation)
- [Watching Noct itself](#watching-noct-itself)
- [Security model](#security-model)
- [Architecture](#architecture)
- [Development](#development)
- [License](#license)

## Quick start

You need a machine with Docker. The image is for `linux/amd64` and `linux/arm64`.

### 1. Start Noct

With `docker run`:

```bash
docker run -d --name noct --restart unless-stopped \
  -p 8080:8080 -v noct-data:/data -e TZ=Etc/UTC \
  ghcr.io/flukejirayu/noct:v0.2.0
```

Or with Docker Compose: save [`deploy/compose.yaml`](deploy/compose.yaml) in an empty
directory, then start it there. The container and the volume get the same names as above, so
the other commands in this README work for both.

```bash
curl -fLO https://raw.githubusercontent.com/FlukeJirayu/NOCT/main/deploy/compose.yaml
```

```bash
docker compose up -d
```

- **Version.** Pin a version tag, as above, so that Noct changes only when you decide. The
  tag `latest` is the newest final release; it never points to a release candidate. All
  versions are on the
  [releases page](https://github.com/FlukeJirayu/NOCT/releases).
- **Time zone.** Set `TZ` to your own zone, for example `Europe/Berlin`. Times in alert
  messages use it.
- **Data.** Keep the volume. Without it, the database is lost when the container is
  removed. To use a host directory (`-v /srv/noct:/data`) instead, give it to the image's
  user first: `sudo chown 65532:65532 /srv/noct`.

The image has a health check, so `docker ps` shows the container as `healthy` or
`unhealthy`. See **Health check** under
[API, metrics and automation](#api-metrics-and-automation).

### 2. Create the admin account

Setup asks for a setup token, so that a stranger who reaches the page first cannot become
the admin. Noct writes the token to its log each time it starts with no user:

```bash
docker logs noct 2>&1 | grep setup_token
```

Open `http://SERVER:8080`, choose a username and a password, and enter the last token shown.
Setup works only once, while no user exists. A restart before setup makes a new token.

On a server that the internet can reach, do not stay on plain `http`: see
[Reverse proxy and HTTPS](#reverse-proxy-and-https).

### 3. Get a first alert

1. Open **Notifications** and select **Add channel**. Choose Discord, Telegram, ntfy,
   Email or Webhook, and fill in its fields ([ntfy](#ntfy) is explained below). Leave **Attach to new monitors automatically** ticked,
   then select **Save**.
2. Select **Send test** next to the channel. The page shows `Test message sent`, and the
   message arrives. It starts with `[🔔 Test]`, or with `[🔔 ทดสอบ]` when alerts are in Thai. A
   webhook gets JSON with `"event": "test"` instead. If sending fails, the page shows the reason.
   For email that is the step that failed and the server's code, for example
   `the mail server refused the login (535)`, but never the server's own text.
3. Open **Monitors** and select **Add monitor**. Enter a name, keep the type **HTTP(S)** and
   enter the URL to watch. Check that your channel is ticked under **Send alerts to**, then
   select **Save**.

Noct checks a new monitor at once. It sends no message when the first check passes. To see
a real alert, add a second monitor with the URL `http://localhost:9`, where nothing
answers. With the default settings it is down after two failed checks, about a minute
later, and Noct sends an alert that starts with `[🔴 Down]`. Delete that monitor afterwards.

When `PUBLIC_URL` is set, each alert ends with a link to the monitor's page, for example
`https://status.example.com/monitors/42`. A webhook gets it in the JSON field `url`. The test
message links to the **Notifications** page instead, so you can check that the address is
right. If you are not logged in, the link opens the login page first. Without `PUBLIC_URL`,
Noct does not know its own address, so alerts have no link and the JSON has no `url`. In ntfy,
the link is not in the text: it opens when you tap the notification.

### Language of alerts

**Notifications** has the setting **Language of alerts**, English or Thai, with an example. It
applies to all channels, and the language of the web UI does not change it. In the API it is
`alertLanguage` (`en` or `th`) in `GET` and `PUT /api/v1/settings`.

- **Default.** A new installation sends English. An upgrade from a version without the setting
  keeps Thai, so nothing changes until you change it.
- **What it covers:** everything Noct words itself, in every type of alert and in test messages:
  the headings, the length of an outage, dates, and the texts about certificates and domains. Not
  translated are monitor names and the result of a check, such as `HTTP 503` or a reason why a
  container is down, which is always in English.
- **When it applies:** from the next alert, without a restart. An alert that is already queued,
  for example for a retry, keeps the language it was made in.

An alert in English:

```
[✅ Up] shop
Was down for 3 min
https://shop.example.com
Time (Etc/UTC): 4 Jan 2027 10:04:05
```

In the JSON of a webhook, the field names and the values of `event`, `status`, `previousStatus`
and `domainState` are the same in both languages, and `time` is always in UTC. Only `message` is
text for people. In `cert.expiring`, `domain.expiring` and the `docker.*` events it is in the
language that the field `language` names. In the `monitor.*` events it is the result of the check, which is often empty in
`monitor.up`, and in a test it is always empty. Do not parse `message`.

### ntfy

[ntfy](https://github.com/binwiederhier/ntfy) sends push notifications to phones and browsers.
You can run your own server or use a hosted one.

1. In the ntfy app, subscribe to a topic on your server, for example `noct-Zk3vR8qTx1`.
2. In Noct, add a channel of type **ntfy** and enter:
   - **Server URL**: `https://ntfy.example.com`, without the topic. A server on your LAN works.
   - **Topic**: the same topic, up to 64 letters, digits, `_` and `-`.
   - **Authentication**: an access token, or a username and password, if your server needs one.
     Over an `http` URL these are sent unencrypted.
   - **Priority when down**: 1 to 5, 4 by default, also used when Docker is
     unreachable. All other messages use 3.
3. Select **Save**, then **Send test**.

**On a public server the topic name works like a password.** Anyone who knows it can read your
alerts, which include the URL of the monitor, and send fake ones. Choose a topic that is hard to
guess, and keep passwords and tokens out of monitor URLs. Noct never shows
the topic again after you save it. If you change the server URL, enter the topic and the token or password again.

If sending fails, Noct shows the HTTP status, for example
`authentication failed (401 Unauthorized)`, or why it could not connect, but never the server's
reply. Redirects are not
followed, so enter the `https` URL if your server redirects to it.

### Run a binary without Docker

The [releases page](https://github.com/FlukeJirayu/NOCT/releases) has archives for Linux,
macOS and Windows (amd64 and arm64), and `checksums.txt` with their SHA-256 sums. For
example, on Linux amd64:

```bash
curl -fLO https://github.com/FlukeJirayu/NOCT/releases/download/v0.2.0/noct_0.2.0_linux_amd64.tar.gz
curl -fLO https://github.com/FlukeJirayu/NOCT/releases/download/v0.2.0/checksums.txt
sha256sum -c --ignore-missing checksums.txt
tar -xzf noct_0.2.0_linux_amd64.tar.gz noct
./noct
```

Noct keeps its data in `./data` unless `DATA_DIR` is set, and writes its log, with the setup
token, to the terminal.

### Build from source

Install the tools listed under [Development](#development), then:

```bash
git clone https://github.com/FlukeJirayu/NOCT.git
cd NOCT
(cd web && pnpm install)
make build    # bin/noct
make docker   # or the image noct:dev, which needs Docker
```

`go install github.com/FlukeJirayu/NOCT/cmd/noct@latest` also works, but it builds
without the web UI and serves only the API. The UI is compiled from `web/` and embedded
by `make build`.

## Upgrade

Read the notes of the new version on the
[releases page](https://github.com/FlukeJirayu/NOCT/releases) first. In the commands, replace
`vX.Y.Z` with its tag. Write down the tag you run now, in case you have to
[roll back](#roll-back):

```bash
docker inspect -f '{{.Config.Image}}' noct
```

If the new version changes the database schema, Noct first writes a backup into the data
volume. See [Automatic backup before an upgrade](#automatic-backup-before-an-upgrade). It
can be as large as the database, so check that the volume has that much free space. The
backup of an earlier upgrade is deleted only after the new upgrade has succeeded; until
then the volume holds the database and two backups.

```bash
docker run --rm -v noct-data:/data:ro busybox sh -c 'ls -lh /data; df -h /data'
```

The automatic backup is in the same volume as the database, so back up the data directory
first, as under [Backup](#backup). To go back to an older version after a schema change, you
need a backup from before the upgrade.

**When `PUBLIC_URL` is `https`:** this version and later refuse a login that did not arrive
over `https`. That includes `http://localhost`, an SSH tunnel to the port of Noct, and scripts
that log in over `http`: use the `https` address, or an existing API key in scripts. Before you upgrade, check that the reverse proxy sends
`X-Forwarded-Proto: https` (nginx and Apache do not do so by themselves) and that
`TRUSTED_PROXIES` has its address. Otherwise nobody can log in after the upgrade, although
browsers that are logged in stay so. Steps 3 and 4 of
[Reverse proxy and HTTPS](#reverse-proxy-and-https) show how, and what to do if you are
locked out. With an `http` or unset `PUBLIC_URL`, nothing changes.

With `docker run`, pull the new image, then replace the container. Use the same volume and
the same options as before:

```bash
docker pull ghcr.io/flukejirayu/noct:vX.Y.Z
```

```bash
docker stop noct
docker rm noct
docker run -d --name noct --restart unless-stopped \
  -p 8080:8080 -v noct-data:/data -e TZ=Etc/UTC \
  ghcr.io/flukejirayu/noct:vX.Y.Z
```

With Compose, change the tag in `compose.yaml`, then:

```bash
docker compose pull
docker compose up -d
```

Without Docker, stop Noct, replace the `noct` binary, and start it again.

Check the result:

1. `docker ps` shows `healthy` within about a minute.
2. The log has the new version, without the `v`, in the line `listening`. If the schema
   changed, it also has the line `database backed up before upgrade` with the path of the
   backup:

   ```bash
   docker logs noct 2>&1 | grep -E 'listening|database backed up before upgrade'
   ```

3. `http://SERVER:8080/api/v1/healthz` answers `"status":"ok"` and the same version.

If the container keeps restarting, `docker logs noct` has the reason. When the backup could
not be written, nothing was upgraded: free some space and start Noct again, or start the
previous image.

## Roll back

What to do depends on whether the upgrade changed the database schema. Look for the backup
line before you remove the container:

```bash
docker logs noct 2>&1 | grep 'database backed up before upgrade'
```

**No such line.** The schema did not change. Start the previous image tag with the same
volume, as under [Upgrade](#upgrade). No data is lost. Do not restore a backup: one that you
find in the volume is from an earlier upgrade.

If the container was recreated since the upgrade, its old log is gone. Treat that case as
"no such line" too. If the schema did change, the previous version does not start and does
not touch the database. Its log says `was written by a newer Noct version`; then continue
below. The `busybox` command under [Upgrade](#upgrade) lists the backup in the volume.

**The line is there.** Restore the backup that it names. **Everything that changed after the
upgrade is lost**: check results, monitors, channels, API keys and a changed password. To
keep a copy of that state, make [a backup](#backup) first; only the newer version can open
it.

1. Stop Noct:

   ```bash
   docker stop noct
   ```

2. Restore the backup. Replace `8` with the number in the backup's file name:

   ```bash
   docker run --rm -v noct-data:/data -e N=8 busybox sh -c \
     'b=/data/monitor-before-upgrade-schema-$N.db && test -f $b && rm -f /data/monitor.db* &&
      cp $b /data/monitor.db && chown 65532:65532 /data/monitor.db && echo restored'
   ```

   If it does not print `restored`, do not go on. Without that backup file, the command
   changes nothing.

3. Start the previous image. With `docker run`, where `vX.Y.Z` is the previous tag:

   ```bash
   docker rm noct
   docker run -d --name noct --restart unless-stopped \
     -p 8080:8080 -v noct-data:/data -e TZ=Etc/UTC \
     ghcr.io/flukejirayu/noct:vX.Y.Z
   ```

   With Compose, put the previous tag back in `compose.yaml` and run `docker compose up -d`.

4. Check the version and the health as under [Upgrade](#upgrade).

## Backup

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

### Automatic backup before an upgrade

When a new version has to change the database schema, it first writes a backup to the data
directory and logs its path:

```
monitor-before-upgrade-schema-<N>.db
```

`<N>` is the schema version before the upgrade. If the backup cannot be written, for
example because the disk is full, Noct stops and does not upgrade the database. After a
successful upgrade only the newest of these backups is kept. It is in the same directory
as the database, so it does not replace backups that you store elsewhere.

### Restore

Stop Noct, replace `monitor.db` with the backup, and delete `monitor.db-wal` and
`monitor.db-shm` if they exist. SQLite would otherwise apply the old log to the restored
file. With the image and volume above, for a backup `noct.db` in the current directory:

```bash
docker stop noct
docker run --rm -v noct-data:/data -v "$PWD":/backup busybox sh -c \
  'test -f /backup/noct.db && rm -f /data/monitor.db* && cp /backup/noct.db /data/monitor.db && chown 65532:65532 /data/monitor.db'
docker start noct
```

To go back to the version you ran before an upgrade, see [Roll back](#roll-back).

A version of Noct does not open a database that a newer one has upgraded. It exits
without changing any file and logs this error:

```
database /data/monitor.db was written by a newer Noct version: its schema version is 9, but this version supports only up to 8; run the newer Noct version, or restore a backup made by this version
```

Run the newer version again, or restore a backup from before the upgrade as under
[Roll back](#roll-back).

## Move Noct to another machine

Settings has a card that writes all monitors and notification channels to a JSON file and reads
such a file on another Noct.

1. On the old machine, open Settings and press **Export to a file**. Tick **Include passwords
   and tokens** to move everything. Without them, monitors that need a password, token or
   address that is not in the file are not imported: create them again on the new machine.
2. Install Noct on the new machine and create the admin account.
3. There, open Settings and choose the file under **Import from a file**. Noct first shows what
   it would create, skip and refuse, and changes nothing until you press **Import**.
4. Follow the links in the result to enter what the file did not have.

To move everything, history and account included, move the database instead: make a
[backup](#backup) and [restore](#restore) it on the new machine. An export is for a fresh start
with the same settings, or for adding them to a Noct that already has others.

| In the file | Not in the file |
|---|---|
| Monitors of every type with all their settings, tags and paused state | Check history, status changes and uptime |
| Notification channels, and which monitor uses which | The admin account, sessions and API keys |
| | Which monitors are pinned |
| | [Maintenance windows](#maintenance-windows) and the [status page](#public-status-page). Create them again on the new machine |
| | The [language of alerts](#language-of-alerts), and settings from environment variables, such as `PUBLIC_URL` |
| | Which container made Noct create a `docker` monitor by itself. The import makes it a normal monitor, as if you had added it |

**Secrets.** Without the option, these are left out, and `secrets` of each item lists them:
- URLs are kept without passwords and query strings: the URL of an `http` or `metric` monitor
  keeps its scheme, host, port and path, and loses the user, password, query string and
  fragment. A token inside a URL path stays in the file, except in these well-known addresses,
  which are cut to the scheme, host and port: Noct push URLs (`/api/v1/push/...`, also
  `/api/push/...`), Telegram bot (`/bot<id>:...`), Discord webhook (`/api/webhooks/...`) and
  Slack webhook (`hooks.slack.com/services/...`).
- the values of request headers (their names stay) and the body of an `http` monitor, and the
  token of a `push` monitor
- everything in the URL of a webhook channel except the scheme, host and port
- Discord webhook URLs, Telegram bot tokens, SMTP passwords, webhook signing secrets, and ntfy
  topics, tokens and passwords

A [read-only API key](#api-metrics-and-automation) gets less: only the scheme, host and port of
every URL, as in its other answers.

With the option, the file has all of them in plain text. Keep it in a safe place and delete it
after the import.

**What an import does with a missing secret:**
- A monitor that lacks a part of its URL, a header value or the body is not created, because it
  would check something else and could show **Up**. The result lists it with the missing parts.
  Create it yourself, or export again with passwords and tokens. You can also write the values
  into the file and import it again. All other monitors are created.
- A channel is created and linked, but shows an error and cannot send until you enter the
  missing value. Then send a test message, which clears the error. Without only its signing
  secret, a webhook still sends, unsigned.
- A `push` monitor gets a new token, so its push URL changes: update the program that sends the
  signal. With secrets in the file it keeps its token, but the host in the URL is the new one.

**Importing twice** creates nothing twice. Monitors are matched by name, and channels by type
and name; one that exists is skipped. A name that occurs twice, in the file or in Noct, is
reported and not imported, so rename one first. An import never changes or deletes what is
already there: updating existing monitors and channels from a file is not supported.

**After the import** the monitors start without a restart. Their first checks are spread over a
minute, so that many monitors of one host do not reach it together. A monitor that is down on the
new machine sends a normal alert after its retries. Stop the old Noct first if you do not want
alerts from both.

A `docker` monitor needs `DOCKER_HOST` on the new machine and is refused without it. A file can
have at most 1 MiB and 1000 monitors; move a larger installation with a database backup.

The same is in the API, see [Export and import](#api-metrics-and-automation).

## Configuration

Configuration is through environment variables. There is no config file. Two settings also
have a command-line flag, which overrides the variable: `-addr` for `ADDR` and `-data` for
`DATA_DIR`. In a container, use the variables: the health check and commands run with
`docker exec` do not see the flags.

| Variable | Default | Purpose |
|---|---|---|
| `PUBLIC_URL` | unset | The URL users open, e.g. `https://status.example.com`. Used to build push URLs and the links in alerts, which have no link when it is unset. When it is `https`, it also sets the `Secure` cookie flag, and Noct refuses a login over plain `http`: see [Reverse proxy and HTTPS](#reverse-proxy-and-https). Set it behind a reverse proxy. It may have a path, e.g. `https://example.com/noct`: see [Serving under a sub-path](#serving-under-a-sub-path). |
| `TRUSTED_PROXIES` | unset | Comma-separated IPs or CIDRs of proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` headers are trusted. The login rate limit uses the first. The second tells Noct that a request came over `https`, which logging in needs when `PUBLIC_URL` is `https`. |
| `TZ` | `Asia/Bangkok` | Time zone for times in alert messages. |
| `ADDR` | `:8080` | Listen address. |
| `DATA_DIR` | `/data` in the image, `./data` otherwise | Directory of `monitor.db`. Noct creates the database with mode `0600`. |
| `DOCKER_HOST` | unset | Docker Engine API address: `tcp://host:port`, `http://host:port` (the same) or `unix:///path`. Turns on docker monitors, the Container page and memory readings per container. |
| `DOCKER_AUTO_MONITOR` | `false` | `true`: Noct creates a docker monitor for each new container and deletes it once the container is gone. `project`: one monitor per Compose project instead. Applies until you change **Automatic monitors** on the Settings page, which then decides. See [Automatic monitors](#automatic-monitors). Needs `DOCKER_HOST`. |
| `RDAP_BOOTSTRAP_URL` | `https://data.iana.org/rdap/dns.json` | The list of registries for [Domain expiry](#domain-expiry), for example a mirror of it. Must be `https` with a public address; `http` works only with a loopback IP address, for tests. |

Noct refuses to start if a value is invalid, for example a malformed `PUBLIC_URL` or
`DOCKER_AUTO_MONITOR=true` without `DOCKER_HOST`.

### Reverse proxy and HTTPS

Noct does not serve HTTPS itself. On a public server, put a reverse proxy with a
certificate in front of it:

1. Set `PUBLIC_URL` to the address that users open, for example
   `https://status.example.com`.
2. Make the proxy redirect `http` to `https`. Noct does not redirect. The `http` site must
   only redirect and never pass requests on to Noct: it could pass on an `X-Forwarded-Proto`
   header that the client made up.
3. Make the proxy send `X-Forwarded-For` and `X-Forwarded-Proto`. Put this in the `https`
   site only:

   | Proxy | Setting |
   |---|---|
   | Caddy | None: `reverse_proxy` sends both. |
   | nginx | `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;` and `proxy_set_header X-Forwarded-Proto $scheme;` |
   | Apache | `RequestHeader set X-Forwarded-Proto "https"` (needs `mod_headers`). `ProxyPass` sends the other. |

   If TLS ends before this proxy, for example at a CDN that connects to it over `http`, these
   settings are not enough: nginx's `$scheme` is then `http`. Make the last proxy pass on the
   header of the outer one, or set it to `https`, but only for requests that really reached
   the outer one over `https`.

4. Set `TRUSTED_PROXIES` to the address from which the proxy connects to Noct. For a proxy
   that runs on the Docker host itself, that address is normally the gateway of the
   container's network:

   ```bash
   docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' noct
   ```

   For a proxy in a container, use the subnet of the network it shares with Noct, for example
   `172.28.0.0/24`, and do not publish the port of Noct. Compose can choose another subnet
   when it creates the network again, and then nobody can log in. Pin it in `compose.yaml`:

   ```yaml
   networks:
     default:
       ipam:
         config: [{ subnet: 172.28.0.0/24 }]
   ```

   **Behind a CDN or a second proxy**, add its address ranges as well, as the provider
   publishes them, for example `TRUSTED_PROXIES=172.28.0.1,203.0.113.0/24`. Noct limits failed
   logins for each client address, and takes the right-most address in `X-Forwarded-For` that
   is not a trusted proxy. Without the ranges that address is the CDN's own, so all users
   share one limit, and a stranger who types wrong passwords can keep you from logging in.
   With them it is the address the CDN reports for the client. A request that goes around
   the CDN still counts under the address it really came from, because Noct trusts the
   header only as far as the chain of trusted proxies reaches.

5. If the proxy runs on the same host, publish the port only there, with
   `-p 127.0.0.1:8080:8080` (or that value under `ports` in Compose), so that nobody can go
   around the proxy.

Recreate the container to apply the changes.

With an `https` `PUBLIC_URL`, Noct refuses these requests with `403` unless they arrived over
`https`, because they can carry passwords or keys: login, creating the admin account, changing
the password, creating an API key, and exporting or importing settings. A request counts as `https` when it comes from an
address in `TRUSTED_PROXIES` and `X-Forwarded-Proto` is `https`. If the header has several
values, each must be `https`. From any other address the header is ignored, also from
`localhost`.

Everything else, such as `/metrics` and `/api/v1/healthz`, still answers over plain `http`.
Those requests can carry secrets too: the session or API key itself, and the passwords and
tokens in a monitor or a notification channel. Use `https` for them on any network that you
do not trust. A refusal also comes too late for the password in that request, which has
already crossed the network: if that network is not trusted, change the password.

If you cannot log in after setting `PUBLIC_URL`, the proxy does not send the header, or its
address is not in `TRUSTED_PROXIES`. The log has a line for a refused login, at most one a
minute for each address:

```bash
docker logs noct 2>&1 | grep 'refused a password'
```

`peer` is the address that the request came from. With `"trusted":false`, add it to
`TRUSTED_PROXIES` if it is your proxy. With `"trusted":true`, the proxy is known but sent the
wrong header: `x_forwarded_proto` is what it sent, empty if nothing.

Fix the proxy or `TRUSTED_PROXIES` and recreate the container. To get in before that, change
`https` to `http` in `PUBLIC_URL` and recreate the container. Noct then accepts a login over
plain `http` again, so change it back as soon as the proxy is right. No data is affected, and
checks and alerts go on in either case.

### Serving under a sub-path

To serve Noct at `https://example.com/noct`, set `PUBLIC_URL` to that URL and point the
reverse proxy's `/noct` at Noct. The proxy may strip the prefix or pass it through; Noct
accepts both. For Apache, in the `https` site only, because the header says that the request
came over `https`:

```apache
ProxyPass        /noct http://127.0.0.1:8080
ProxyPassReverse /noct http://127.0.0.1:8080
<Location "/noct">
    RequestHeader set X-Forwarded-Proto "https"
</Location>
```

Noct's icon is then at `/noct/favicon.ico`. `/favicon.ico` at the root of the host is not
passed to Noct, so it stays with whatever else you serve there.

The session cookie is then limited to `/noct/`, so the browser does not send it to other
sites on the host. That is the only isolation a shared host gives: a page from another
site on the same host can still call Noct's API as a logged-in admin who opens it. Use a
host name of its own for Noct unless you trust everything else served from that host.

## Monitor types

| Type | Passes when | Notes |
|---|---|---|
| `http` | The status code is in the accepted list (default `200-299`) and the optional keyword is in the body (or absent, when inverted) | GET, HEAD or POST. Custom headers, up to 20 redirects, optional TLS verification skip. Alerts when the certificate has 21, 14 and 7 days left, and before the [domain name expires](#domain-expiry). |
| `tcp` | A connection opens within the timeout | |
| `ping` | ICMP echo replies arrive | Uses unprivileged ICMP sockets. See [Ping in containers](#ping-in-containers). |
| `dns` | The name resolves, and matches the expected value if one is set | A, AAAA, CNAME, MX, TXT and NS records. Optional custom resolver. |
| `push` | A signal arrives at `/api/v1/push/{token}` within the interval | For cron jobs and backups. `?status=down` marks the monitor down immediately. |
| `docker` | Every selected container is running, and its healthcheck (if any) is healthy | One container or a group of up to 50. See [Docker integration](#docker-integration). |
| `memory` | The host, or every selected container, uses less memory than the threshold | In percent or MB. See [Memory alerts](#memory-alerts). |
| `disk` | The filesystem at a path is not fuller than the threshold | In percent, counted like `df`. A container needs an extra mount only for another disk. See [Disk monitors](#disk-monitors). |
| `metric` | One metric from a Prometheus exporter is not above, or not below, the threshold | See [Metric monitors](#metric-monitors). |

Every type has the same scheduling settings:

- Check interval: 20 s to 24 h.
- A separate retry interval while the monitor is pending.
- Timeout. Push monitors do not use it.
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
  to up. A new monitor also alerts if its first confirmed status is down, but not if it is
  up. A flap that recovers within the retries sends nothing.
- **Counters survive a restart.** The retry count, the last confirmed status and the
  alert queue are stored, and the next check continues from them.
- **Delivery is queued and retried.** Each alert is delivered from a persistent queue.
  A failed send is retried after 5 s, 30 s and 2 minutes. If the fourth attempt fails too,
  Noct drops the alert, so an outage of the chat service that lasts longer than about 2.5
  minutes can lose alerts. The Notifications page then shows `Last delivery failed` with the
  reason, and the log has the line `notify gave up`.
- **Monitors that would alert nobody are marked.** The monitor list shows `No channel` on a
  monitor with no notification channel, and `Channel failing` when the last delivery failed
  on every channel it has. The **Alerts reach nobody** filter lists only these monitors, and
  works together with the search, status, type and tag filters. Paused monitors are not marked.
  `Channel failing` goes away after the next alert or test message that is delivered.
- **Certificates that expire soon are on the overview.** **Needs attention** lists the `http`
  monitors whose certificate has 21 days or less left, or has expired, the soonest first. It
  shows 5 until you ask for the rest. This does not depend on the alert setting of the
  monitor. Certificates and domains count under **Expiry** there, not under **Warning**, and do
  not change the status of a monitor. Paused monitors are left out, because Noct does not know
  whether their certificate was replaced.
- **Pin the monitors you care about most.** Pin or unpin one from its row menu or its page, or
  several at once from the bar for selected monitors. Pinned monitors are listed in the menu and
  on the overview with their status. Both show up to 8, by name with paused ones last, and a
  link to all of them. Problems are the last to be left out. The **Pinned** filter lists them
  all. Pinning changes nothing else: checks, alerts and history go on as before. A pinned
  monitor that Noct created for a container is still deleted when the container is gone, and
  the pin goes with it.
- **The monitor list can be sorted.** It starts with problems first: down, then pending, then
  unknown, then monitors that fail during [maintenance](#maintenance-windows), then pinned
  monitors, then the rest. The other orders ignore pins. On a wide screen, click a
  column header to sort by name, last response or 24-hour uptime: the first click sorts
  ascending, the second descending, and the third goes back to problems first. **Status** is
  already the sorted column at the start, so its first click puts problems last and its second
  goes back. On a small screen, use **Sort by**. Monitors without a value come last, and paused
  ones after them, in both directions. A new response time does not move a row by itself, and
  the order stays as it is while the pointer or the keyboard focus is in the list.
- **The address keeps the filters and the order**, for example
  `?q=shop&tag=prod&pinned=1&sort=uptime&dir=asc`, so Back, a reload and a shared link show the
  same list.
- **Search from any page.** Press Ctrl+K (⌘K on a Mac) or `/`, or use the search button in the
  header, to find a monitor by name, address, tag or type, a container by name, project or
  image, or a page. Several words must all match, in any order. The search field of the monitor
  list finds the same monitors. With an empty field, the monitors with a problem are listed.
- **One action for several monitors.** Tick monitors in the list, or tick **Select all shown**
  to take every monitor that matches the filters, and then pause, resume, pin, unpin,
  delete, start maintenance or attach channels to all of them. For example, filter by **Alerts reach nobody**,
  select all shown and attach a channel. Channels that a monitor already has stay attached. Changing a filter
  deselects the monitors it hides. Pause, resume and pin apply to the selected monitors that are
  shown. Delete and attach first ask, and apply to exactly the monitors listed in the
  confirmation, even if the list changes while it is open. To delete, type the monitor's name,
  or the number of monitors when there are several. If some monitors could not be changed, the
  result names them and says why.

- **Docker itself is one alert.** When Noct cannot reach Docker, you get one alert about
  Docker, not one per container. See [When Docker is unreachable](#when-docker-is-unreachable).

A webhook channel receives each alert as JSON:

```json
{
  "event": "docker.reachable",
  "monitor": { "id": 0, "name": "Docker", "type": "docker", "target": "" },
  "status": "up",
  "previousStatus": "down",
  "message": "Docker answers again",
  "language": "en",
  "time": "2026-01-02T03:04:05Z",
  "downtimeSeconds": 300,
  "url": "https://status.example.com/containers"
}
```

| `event` | Sent when |
|---|---|
| `monitor.down`, `monitor.up` | A monitor's confirmed status changes. |
| `monitor.still_down` | A monitor is still down after the number of checks set for repeated alerts. |
| `cert.expiring` | A TLS certificate has 21, 14 or 7 days left, or has expired. |
| `docker.unreachable`, `docker.reachable` | Noct can no longer reach Docker, or can again. `monitor.id` is 0, as these are about no single monitor. |
| `test` | You press the test button. `monitor.id` is 0 and `monitor.name` is the channel's name. |

`previousStatus` and `downtimeSeconds` are `null` where they do not apply, and `url` is
missing when `PUBLIC_URL` is unset.

Raw check results are kept for 7 days. 10-minute rollups are kept for 30 days and
1-hour rollups for a year. A background job purges expired rows in small batches, so
writes are never blocked for long. Purging 1 million rows holds the write lock for at
most about 11 ms at a time.

### Incidents

The **Incidents** page lists every outage, newest first: the monitor, when it went down, how
long it lasted, the message of the check that found it, and the channels that the first down
alert went to (not later reminders). Each channel shows `Sent`, `Failed` or `Sending`, and
`No channel` means that nobody was told. Filter by monitor, by time range, and by ongoing or
ended. The filters are in the page's address, so a filtered list can be bookmarked. The list
updates by itself.

An incident starts when a monitor is confirmed down. It ends at the monitor's next status:

| What happens during the outage | The incident |
|---|---|
| A check passes | Shows as `Resolved`. |
| Somebody pauses the monitor | Shows as `Ended (paused)`, because Noct no longer checks. |
| Somebody changes the check settings | Shows as `Ended (settings changed)`, because the monitor starts over. If it still fails, a new incident starts. The check settings are the target and the other options of the check, the interval, the retry interval, the timeout, the retries and the inverted result. The name, the tags, the channels, how often the alert repeats, and the certificate and domain expiry warnings are not: changing those keeps the status, the incident and the alert that was sent. |
| Docker cannot be reached | Stays open until Docker says that the containers run again. No new incident starts for the monitors that [cannot be checked](#when-docker-is-unreachable). |
| Noct restarts | Stays open. Time while Noct was stopped counts. |
| A maintenance window starts or ends | Stays open, and the time in the window counts. No new incident starts inside a window. |
| Somebody deletes the monitor | Disappears, with the monitor's other history. |

Incidents are kept for a year (366 days) after they end. An ongoing one is kept however old it
is. The first start after the upgrade also makes incidents from the status changes already
stored. Older versions did not store why an outage ended or which channels were told, so those
show `Ended` and `Not recorded`.

## Maintenance windows

A maintenance window tells Noct about planned work, so that the work causes no false alerts and
does not count as downtime. The **Maintenance** page lists the windows that are active, upcoming
and past.

- **What it covers:** monitors that you choose, every monitor with a tag, or all monitors. Tags
  are looked up while the window is active, so a monitor that you add or tag later is covered
  too, and so is one that Noct [created for a container](#automatic-monitors). A window whose
  chosen monitors were all deleted stays in the list and covers nothing.
- **When:** once, for 1 minute to 7 days, or every week on the days you choose, for up to 24
  hours, with an optional last day.
- **Start maintenance** in a monitor's row menu, on its page or in the bar for selected monitors
  starts a window at once, for 15 minutes, 1 hour, 4 hours or a time you enter. **End now** ends
  an active window for all its monitors. A weekly window that you end starts again the next time.

While a monitor is in a window:

| | |
|---|---|
| Checks | Go on as usual. A check that fails shows `Maintenance` and "last check failed"; the reason is on the monitor's page. One that passes shows `Up`, marked as in maintenance. |
| Down, still-down and recovery alerts | Not sent for anything that begins inside the window. This includes memory alerts. |
| A monitor that was down before the window | You were told about it, so its incident stays open. If it recovers inside the window, the incident ends and you get the recovery alert. Reminders stop until the window ends. |
| An alert that was queued before the window | Still sent: the failure was before the planned work. |
| Certificate and domain expiry alerts | Sent as usual. They are about a date, not about the work. |
| Docker cannot be reached | Shows `Maintenance`. The channels of the monitor hear of it only if it [goes on after the window](#when-docker-is-unreachable). |
| Incidents | None starts. |
| Uptime | A check inside the window counts as neither up nor down, whether it passes or fails, and its response time is not in the averages. For a 10-minute or 1-hour period that is only partly in a window, the checks outside it decide. A period with no other checks has no uptime. |
| Paused monitors | Stay paused. |

**When the window ends**, Noct checks the monitors at once, with the retry count at zero. One that
still fails goes down after its usual retries, so with 0 retries the alert comes a few seconds
after the end. With retries, it also takes that many retry intervals. It is sent once per
channel. If the monitor was already down before the window, the same incident goes on and there
is no second down alert. A push monitor gets one full interval to send its next signal.
Noct runs at most 50 checks at the same time, also at the end of a window, so with many slow
monitors some checks wait for their turn and the first alert can come later than that.

Windows that overlap count as one, so a monitor leaves maintenance when the last of them ends. A
change to a window, or deleting it, takes effect at once. A window that starts in the past counts
from the moment you save it: earlier results stay as they are. A restart of Noct changes nothing.
If a window ended while Noct was stopped, the monitors are treated as if it had just ended.

**Time zones and daylight saving.** A one-time window is a start and an end instant; the page
shows them on your own clock. A weekly window follows the clock of its time zone, which starts as
your browser's zone:

- If the clocks skip the start time, the window starts at the moment they change.
- If the clocks show the start time twice, the window runs once, from the first of them.
- The length is elapsed time, so a window that spans a change ends an hour earlier or later on
  the clock.

One-time windows are deleted 366 days after they end. Windows are not in the
[export file](#move-noct-to-another-machine).

## Public status page

One page that customers or teammates can open without logging in. It shows whether the services
that you choose work, and nothing about how or where they run. It is off until you turn it on.

1. Open **Status page** in the menu and enter a title.
2. Add monitors. Give each one a **display name**, and a group if you want headings. Noct leaves
   the display name empty on purpose: the name of a monitor can say more than visitors should know.
3. Tick **Publish the status page** and save. The page is at `/status`, for example
   `https://status.example.com/status`, or `https://example.com/noct/status` under a
   [sub-path](#serving-under-a-sub-path).

| A visitor sees | A visitor never sees |
|---|---|
| The title, the description, display names and groups | The name, ID, type and tags of a monitor |
| For each service: operational, down, maintenance, no data, or not monitored (paused) | URLs, host names, IP addresses, ports, container and project names |
| Uptime over 90 days to 0.1%, and for each UTC day whether there was no, some or much downtime (10% of the day or more) | Check intervals and response times |
| Outages of the last 14 days, at most 100: start, end and length, to the minute | Error messages and status codes |
| When maintenance of a listed service is going on or comes next, the next 50 at most | The name and note of a maintenance window |
| When the page was updated | Monitors that are not on the page, or how many there are |
| | Notification channels, your user name and the version of Noct |

- A service in a maintenance window shows maintenance and not down, and the time in the window
  is no downtime, also when the outage began before the window: the length of the outage and
  the uptime leave it out. Noct takes the windows as they are stored now, so the past
  changes with them: when you delete or change a window, end a weekly window early a second
  time, or give a monitor a tag that a window names. A failed check that is still being
  retried is not shown as down.
- The uptime on the page is the share of time without an outage, with outages counted to the
  minute, and as a minute at least. Outages that fall into the same minute are one outage on
  the page, and so are two of which the second begins in the minute in which the page lets the
  first end. One that is going on counts up to the end of the minute that is running. 100 means
  no outage at all, and 0 that the service was never up: with a little downtime the page says
  99.9, with a little uptime 0.1. It is not the share of checks that passed, which you see when
  you are logged in, so the two numbers differ a little. A day is left out when Noct has no
  result of the service on it, nor on the day before.
- While Noct cannot run its checks, every service shows "No data" and not its last status.
  So does a single service whose latest check could not tell whether it is up, unless it is
  down or in maintenance.
- The page does not depend on how many checks there were, only on when outages began and ended,
  to the minute. Somebody who watches the page all the time sees a status change within 15
  seconds, and from the times of many outages can still estimate how often you check. When you
  resume or edit a monitor, or add a new one, while its service fails, the page says "No data"
  until the retries are used up: how long that takes is your retries times your retry interval.
- A deleted monitor disappears from the page. That includes a monitor that Noct
  [created for a container](#automatic-monitors) and deletes with it.
- The page is in Thai or English, light or dark, as the browser is set, and has a language button.
  Your title, description and names are shown as you wrote them. It updates every minute.
- Search engines are told not to list it (`X-Robots-Tag: noindex`), unless you tick **Let search
  engines list the page**.
- While the page is off, `/status` and its API path answer as any address that does not exist.

Noct works the page out at most once in 15 seconds, however many visitors there are. Browsers and
proxies may keep the data for another 15 seconds, so a change can take 30 seconds to show.

The numbers have limits that you will hardly meet. With more than 50,000 outages of the listed
services in 90 days, the oldest are not counted. Within the outages of one service, at most the
5000 latest separate times of maintenance are left out. In an outage that has lasted more than
366 days, maintenance before those days still counts as downtime. And an outage that began before
the 90 days is joined with at most 10,000 older ones that touch it.

The page reads only `GET /api/v1/public/status`, which you can use too. It needs no login and sets
no cookie. The settings are at `GET` and `PUT /api/v1/status-page`; a read-only API key can read them.
They are not in the [export file](#move-noct-to-another-machine).

### A domain of its own

Visitors who know the address of the status page can also find the login page of Noct next to it,
and `/api/v1/healthz`, which shows the version. To keep those apart, give the page its own domain and let
the proxy pass on only its two addresses. Caddy:

```
shop-status.example.com {
	@page path /
	handle @page {
		rewrite * /status
		reverse_proxy 127.0.0.1:8080
	}
	handle /api/v1/public/status {
		reverse_proxy 127.0.0.1:8080
	}
	handle {
		respond 404
	}
}
```

nginx, inside the `server` block of that domain:

```nginx
location = / { proxy_pass http://127.0.0.1:8080/status; }
location = /api/v1/public/status { proxy_pass http://127.0.0.1:8080; }
location / { return 404; }
```

This works the same when `PUBLIC_URL` has a sub-path. Do not change `PUBLIC_URL`: it stays the
address where you log in.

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
  project or one by one. Projects start folded, and each one's header counts its containers
  that need a look or have stopped. Search by name or image, and filter by state (running,
  warning, stopped) or by project; a search or filter unfolds what it finds. From there you can open a container's log, or create a monitor
  for one container.
- **One monitor per project.** On the Container page, "Add group monitor" in a project's
  header creates a monitor for the running containers of that project with one click: it has
  the project's name, the default settings and the default alert channels, and you can edit
  it later. "One monitor per project" does the same for every project that has none. If
  some of those containers already have a monitor of their own, Noct asks first whether to
  delete them; that also deletes their history, and without it one outage alerts twice. A
  project that has a group monitor shows a link to it instead.
- **Overview.** One card per Compose project shows the state of its containers and its RAM
  as a share of the server's. A stopped container is grey, not red, because a job that
  finished is not an outage. Up to 6 projects are shown, those with a problem first.
  **Choose projects** shows exactly the ones you tick instead, and the page then says how many
  are left out and how many of those have a problem. The choice is kept in the browser.
  **24 h**, **7 days** and **30 days** above the cards for the average response time, uptime,
  slowest monitor and outages set their range. Each card shows the change from the same length
  of time before.
  Everything else on the page shows the present. A monitor that is newer than the range counts
  only for the time it has existed: one that was added 3 days ago shows its uptime over 3 days.
  The cards then say from when there is data. The changes count only monitors that were already
  checked at the start of the length of time before, so with **30 days** the first ones appear
  after 60 days. A dashed end of a line is a period that is not full, such as today.
- **Live log viewer.** The server streams the log over SSE. The viewer has a line
  filter and a level filter (all, warnings and errors, errors only), colours lines by log
  level and keeps up to 5000 lines. It opens on the live tail; **Time** loads the last 15
  minutes, 1 hour, 6 hours or 24 hours instead and then goes on live. A range loads at most
  the newest 1000 lines of each container, and a note says when that limit was reached.
  ANSI colour codes are stripped, and lines longer than 16 KiB are cut. The page of a docker monitor shows the
  logs of all its containers in one view, merged by time, with each container's name in
  its own colour, and a dropdown to read one container alone. A container's own log page
  has a dropdown to switch to another container.

A group is one monitor with one status and one alert. Its message names the containers
that failed, for example `2 of 5 down: shop-db-1: exited with code 1; …`. If a second
container fails while the group is already down, no new alert is sent. Use separate
monitors where each container needs its own alert.

Noct sends only `GET` requests to the Engine API. Even so, the raw Docker socket grants
full control of the host, so put a read-only socket proxy in front of Noct.
[`deploy/compose.yaml`](deploy/compose.yaml) contains this setup as commented lines:

```yaml
services:
  docker-proxy:
    image: tecnativa/docker-socket-proxy
    environment: { CONTAINERS: 1 } # GET /containers/* only; POST stays off
    volumes: ["/var/run/docker.sock:/var/run/docker.sock:ro"]
  noct:
    image: ghcr.io/flukejirayu/noct:v0.2.0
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

### When Docker is unreachable

**No answer** means that the connection is refused or breaks off, that the request takes longer
than the timeout of the monitor, or that a proxy in between answers 502, 503 or 504. That says
nothing about your container, so Noct does not call it down. Every other answer counts: a
container that Docker reports as stopped or missing, or cannot read (such as a 500 error), fails
its monitor and alerts as usual, also while Docker comes and goes.

- **Monitors without an answer show as unknown.** The overview has one row for all of them, and
  the page of each shows the reason. The status at the top of every page counts them as unknown,
  not as warnings. These checks do not count in the uptime, nor as one of the
  retries of the monitor.
- **Noct then asks Docker itself, every 10 seconds**: about the containers of the monitor that
  got no answer, and about those of other monitors, to learn whether Docker answers at all.
  These questions are not checks. They are not stored, use up no retry and count in no uptime,
  an answer to one changes no status, and a restart of a container that the next check should
  report is still reported by it. When Docker answers again about a monitor whose check had no
  answer, Noct checks that monitor at once, not only after its interval. Apart from that a
  monitor is checked when it is due, so its retries are never used up faster than its interval
  allows. A monitor of several containers asks about all of them at the same time, so one that
  gets no answer does not hide what Docker says about the others.
- **If Docker answers no monitor, you get one alert**, `docker.unreachable`, with the number of
  docker monitors. Before that, Noct has asked about every docker monitor and got no answer
  about any: first about one that still had its answer, and when that fails too, about all the
  others at once, also those that have their own alert. While a check or a question of one that
  lacks no answer yet is still on its way, it is no outage. Afterwards Noct goes on asking, and the first answer shows that Docker is there after
  all. The alert goes once to each channel that an active docker monitor uses. A docker monitor
  without a channel tells nobody. With more docker monitors than Noct asks about at a time, it
  asks in turns, so none is left out. If Docker still answers the container list, the text says so.
- **You get one alert when Docker is back**, after it has answered for 90 seconds without a
  break: every check and every question that began in that time got its answer, about every
  container that it asked about. Those of a monitor that has its own alert do not count. Until then a
  new silence is part of the same outage. The alert has the length of the outage and goes to
  the same channels, even if Noct restarted in between.
- **If Docker answers other monitors, but not this one**, that monitor alerts alone, once, as
  `monitor.down` with the text `Docker does not answer about` and the name. That may follow
  from a check or from one of Noct's questions, whichever is the third time and 2 minutes
  after the first. It counts as down once, and the next checks as unknown. Noct goes on asking
  about it once a minute, and checks it at once when Docker answers. An answer about one of several containers of a
  monitor is an answer too: such a monitor alerts alone, and it is no outage of Docker.
- **An answer to one of Noct's questions counts like an answer to a check.** While Docker
  answers those about a container, its monitor does not alert for want of answers, even if its
  own checks happen to get none: it shows as unknown until a check gets through. A Docker that
  answers only some requests can still leave a monitor without any answer for 2 minutes. Then
  that monitor alerts alone, and recovers with the next answer.
- **A monitor that you add or resume while Docker is unreachable** is told of the outage only
  when Docker did not answer about it either: its first check, or a question of Noct before that.

The timing is fixed:

| What | When |
| --- | --- |
| Docker counts as unreachable | when a check or a question of every docker monitor began 20 seconds or more after the silence began, and ended without an answer. The silence begins when a monitor that had its answers gets none, or with the first request without an answer that began after Docker's latest answer. With timeouts of 10 seconds that is about 40 seconds. A shorter interruption sends nothing. |
| No monitor gets an answer, but the container list does | after 2 minutes and three times without an answer, checks and questions together |
| One monitor alone gets no answer | after 2 minutes and three times without an answer, checks and questions together |
| Docker counts as back | after 90 seconds of answers, and when the checks and questions that began in them have ended |
| The next alert that Docker is unreachable, per channel | at least 10 minutes after the last one. An outage that begins earlier alerts when the 10 minutes have passed, if Docker is still away. |

A check that hangs takes the timeout of its monitor, and so does a question about its
containers, so a long timeout makes each of these longer: three times with a timeout of 60
seconds take over 3 minutes. Docker monitors that hang do not hold up monitors of other types.
More than 50 of them wait for each other, but Noct's questions do not wait for them. Noct asks
about at most 50 monitors at a time, so with more docker monitors than that, or with long
timeouts, it takes longer until Docker counts as unreachable: with 120 monitors and timeouts of
60 seconds about 5 minutes.

Some orders of events make these times longer or the alert less exact:

- A request that began before Docker's latest answer and ends without one says nothing about the
  time after that answer. Noct asks again about that monitor before Docker counts as unreachable.
- A request that began in the first 20 seconds does not count either, however long it hangs, and
  Noct asks again when it has ended. With requests that hang and timeouts of 60 seconds, Docker
  counts as unreachable after about 2 and a half minutes.
- A monitor alerts alone only by a check or a question that began after Docker answered about
  another container. If that answer comes while the request is still on its way, the alert waits
  for the next one.
- If one container of a monitor is stopped or missing and Docker does not answer about another,
  the monitor is down, as Docker said. For the question whether Docker is there, the answer counts
  when it came, and the missing one is a break.
- After a restart, Noct checks at once every docker monitor that was down or whose latest check
  had no answer. What it had counted for the monitors that got no answer starts anew.
- If the container list answers after the monitors went without an answer, Docker is not away:
  the alert then comes after the 2 minutes of the second row, not after 20 seconds.
- A monitor that has its own alert is asked about once a minute. With one of those, the alert
  that Docker is unreachable can take up to a minute longer.
- Answers to the container list count for the 90 seconds too. With long intervals, Docker can
  count as back while Noct has not asked about a container again; the next check without an
  answer begins a new silence.
- The number of docker monitors in the alert is the number at that moment. Channels that are told
  at different moments, such as after a maintenance window, can get different numbers.

So a docker monitor that keeps failing always has an alert that is open: its own, or the one for
Docker. With an interval of 60 seconds, a timeout of 10 seconds and one retry that takes about 12
minutes at worst, and usually much less. Only when Docker goes away again within 10 minutes of the
last such alert can it take until those 10 minutes are over.

**During a [maintenance window](#maintenance-windows)** a docker monitor without an answer shows
`Maintenance`, not unknown. The alert does not count it, and its channels hear nothing of an
outage for its sake. So if Docker goes away while every docker monitor is in a window, nobody
hears of it. If Docker is still away when the window ends, the monitor becomes unknown, not down,
and its channels get `docker.unreachable` after its first check without an answer. A channel that
was told of an outage before the window started also hears in the window that Docker is back.

If you pause or delete the last docker monitor during an outage, the outage stays open. It is
the same outage when you resume the monitor, so there is no second alert. With no docker monitor
left, the outage ends when Docker has answered the container list for 90 seconds without a
break, and the channels that heard of it hear that Docker is back.

Only monitors of type `docker` work this way. A `memory` monitor for containers still goes
down and alerts by itself when Docker cannot be read.

A socket proxy that forbids the container list answers it with 403. That is an answer, so the
checks of single containers work as described here. The containers page and automatic monitors
do need the list.

In the API, `GET /monitors` keeps the last known `status` of a monitor during an outage, and the
latest entry of `recent` has the status `unknown`. `/metrics` leaves out `noct_monitor_up` for
such a monitor, because it is neither 1 nor 0. Alert on `noct_docker_up == 0`.

### Automatic monitors

Turn this on under **Settings → Automatic monitors**: off, one monitor per container, or
one per Compose project. No restart is needed. Until you change it there, the value of
`DOCKER_AUTO_MONITOR` applies (`true` is one per container). After that the setting
decides and the variable is ignored; the log line `docker monitors enabled` at start
says which of the two is in use.

While it is on, Noct reads the container list every minute. Each new container gets a
monitor with default settings, the tags `docker` and `auto`, and the default alert
channels.

- **Turning it on.** Containers that exist when you turn it on are recorded, not
  monitored, also after it was off for a while. For those, use "One monitor per project"
  on the Container page.
- **Turning it off.** Noct stops creating and deleting monitors. The monitors it created
  stay, also when their container is removed later.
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
  yours, so Noct no longer cleans it up. Pausing it, or attaching channels to it from the
  monitor list, does not.
- **Each name is handled once.** If you delete an auto-created monitor, it is not
  recreated, and a container that already has a monitor does not get a second one. After
  Noct deletes a monitor itself, a container that returns under that name counts as new.
- **Groups.** A new container of a Compose project joins the project's group monitor, if
  there is one. Groups that mix projects are left alone. With one monitor per Compose
  project, Noct starts such a group, named after the project, for
  new containers of a project that has none. Containers outside Compose still get their
  own monitor.
- **Opt-out.** Give a container the label `noct.monitor=false` to keep it out.

## Memory readings

Every minute, Noct records how much memory the host uses and, with `DOCKER_HOST` set, how
much each running or paused container uses. The Memory page shows the latest reading, history for up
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

## Disk monitors

A `disk` monitor warns before a disk fills up. On each check it measures the filesystem that
holds `path`, and it is down while more than `threshold` percent is used (1 to 99; usage equal
to the threshold is up). It needs Linux or macOS. The message has the numbers, and the type of
the filesystem when it is known:

```
/data is 91% full (limit 85%), 15 GiB free of 160 GiB (xfs)
```

- **Percentage.** `used / (used + available)`, rounded up, as in the `Use%` column of `df`.
  "Available" is what normal users can still write. On ext4, the blocks reserved for root do
  not count, so 100% means that programs can no longer write although root still can.
- **macOS.** APFS volumes share their free space. Noct counts the space that all of them use,
  while `df` counts one volume, so Noct can show a much higher number, above all for `/`.
- **No reading** also counts as down: the path is missing, is not a directory or cannot be
  read, or a network mount does not answer within the timeout.
- Inodes are not checked.
- Noct does not chart disk usage or keep averages of it. The value appears only in the check
  messages: those of single checks are kept for 7 days, and the one at each status change as
  long as the monitor exists.

### Which path to use

The default path is `/`. It works with and without a container.

**In a container, `/data` (or `/`) already measures the host disk that holds Docker's data.
Mount something only to watch another disk.** `/` shows `overlay` as its type, but its numbers
are those of that host disk. `/data` is on the same disk unless you put the volume elsewhere.

```json
{ "name": "Server disk", "type": "disk", "disk": { "path": "/data", "threshold": 85 } }
```

**Another disk.** Create an empty directory on that disk and mount only this directory,
read-only. Any directory gives the numbers of the whole filesystem that holds it. For a disk
at `/mnt/backup`, after `sudo mkdir /mnt/backup/noct-watch`, in `compose.yaml`:

```yaml
services:
  noct:
    volumes:
      - noct-data:/data
      - type: bind
        source: /mnt/backup/noct-watch
        target: /disks/backup
        read_only: true
        bind: { create_host_path: false }
```

With `docker run`, add
`--mount type=bind,source=/mnt/backup/noct-watch,target=/disks/backup,readonly`. Then set the
path to `/disks/backup`.

**A disk that is not mounted is measured as its parent.** If `/mnt/backup` failed to mount, the
directory is on the root disk, and the monitor reports the root disk without an error. The
short form `-v /mnt/backup/noct-watch:/disks/backup:ro` hides this, because Docker creates a
missing directory. With the forms above, the container does not start while the directory is
missing, so all monitoring waits for that disk. After you create the monitor, check once that
the total size in its message is that of the disk you mean.

**Last option: the whole host.** `-v /:/host:ro` makes every disk that was mounted when Noct
started visible under `/host`, for example `/host/mnt/backup`. It also lets the container read
every host file that is readable by all users, so prefer one directory for each disk.

## Metric monitors

A `metric` monitor reads one metric from an exporter's page in the Prometheus text format,
for example a GPU's temperature, and compares it with a threshold on each
check. Noct does not chart the metric or keep averages of it. The value appears only in the
check messages: those of single checks are kept for 7 days, and the one at each status change
as long as the monitor exists.

| Field | Meaning |
|---|---|
| `url` | The exporter's address, e.g. `http://nvidia-gpu-exporter:9835/metrics`. Noct itself must be able to reach it: inside a container, `localhost` is Noct. |
| `metric` | Full series name, for a histogram or summary with its suffix, e.g. `request_seconds_count`. |
| `labels` | Optional. Only series with all of these label values count, e.g. `gpu` = `0`. Exact match. Up to 20 labels, with names of up to 200 and values of up to 500 characters. |
| `aggregate` | Turns several matching series into one value: `max` (default), `min`, `sum` or `avg`. |
| `op`, `threshold` | Down while the value is greater than (`gt`) or less than (`lt`) the threshold. A value equal to the threshold is up. Use the metric's own unit. |

- **No value counts as down:** the exporter cannot be reached or does not answer 200, the page
  is not in the text format, no series matches, or the value is NaN. When several series
  match, those that are NaN are skipped.
- **To reverse the comparison, change `op`. Do not use Invert:** it also inverts errors, so an
  exporter that cannot be reached would count as up.
- The response can be up to 8 MiB after decompression, and each line, comments included, must be
  shorter than 64 KiB. Anything larger fails.
- Noct connects directly and ignores `HTTP_PROXY`. There are no settings for a login, custom
  headers or skipping TLS verification, so keep the exporter on a private network.

### Example: NVIDIA GPU

The form has presets for the temperature, free VRAM and utilisation of a GPU, for
nvidia_gpu_exporter and dcgm-exporter. A preset only fills in the fields, and you can change
them all. Its thresholds are starting points, not limits set by the vendor.

Add an exporter to the Compose file that runs Noct. Both then share a network, and no port
needs to be published. The host needs the NVIDIA driver and the NVIDIA Container Toolkit.

```yaml
services:
  nvidia-gpu-exporter:
    image: utkuozdemir/nvidia_gpu_exporter:2.2.0
    restart: unless-stopped
    environment: { NVIDIA_DRIVER_CAPABILITIES: utility }
    deploy:
      resources:
        reservations:
          devices: [{ driver: nvidia, count: all, capabilities: [gpu] }]
```

This monitor is down while any GPU is hotter than 85 °C:

```json
{
  "name": "GPU temperature",
  "type": "metric",
  "metric": {
    "url": "http://nvidia-gpu-exporter:9835/metrics",
    "metric": "nvidia_smi_temperature_gpu",
    "op": "gt",
    "threshold": 85
  }
}
```

NVIDIA's own dcgm-exporter works too: see its
[install guide](https://docs.nvidia.com/datacenter/dcgm/latest/gpu-telemetry/dcgm-exporter.html).
Version 4.9.0 renamed metrics and changed units (utilisation from percent to 0-1, memory
from MiB to bytes), so check the metric name and the threshold after an upgrade.

## Domain expiry

An `http` monitor can warn before the registration of its domain name runs out. Noct reads the
date from the domain's registry and alerts when 30, 14, 7 and 1 days are left, and once more
when the domain has expired. Each alert is sent once, and a renewed domain starts over. A channel
that you link after an alert was sent gets the next one. The monitor's page shows the date, and
**Needs attention** on the overview lists every domain with 30 days or less.

- **The option** is **Warn before the domain expires** in the monitor's HTTP settings
  (`http.domainExpiryAlert` in the API). It is on for a new `http` monitor. It stays off for
  monitors from before the upgrade to the version that added it, until you turn it on. The
  check does not read this option, so changing it keeps the monitor's status and open incident.
  An import from an older export leaves it off too.
- **Which domain.** The part of the host that somebody registered: `example.co.th` for
  `https://www.example.co.th/`. Monitors on the same domain share one lookup and one alert. The
  alert names up to five of them, opens the first, and goes once to each channel that any of them
  has. IP addresses, local names such as `nas.lan`, and names that a hosting company gives out,
  such as `name.github.io`, have no registration, so the option does nothing for them.
- **Registries without a date.** Some country domains have no RDAP service or do not publish
  the date. The monitor's page says so, and Noct never alerts about it.
- **On the expiry date** Noct asks the registry again, within 15 minutes after the date passes.
  Until the registry answers, the web says that the date has passed, not that the domain has
  expired. Some registries extend the date by themselves at that moment: Noct then shows the new
  date and sends no "expired" alert, even if the renewal is not paid yet.
- **A domain that disappears.** If the registry gave a date before and then says that it does not
  know the domain, Noct alerts once with the last known date, and again only if the domain comes
  back and disappears again. It stays in **Needs attention** until then.
- **An alert is not an incident**, and it does not change the monitor's status. A webhook gets the
  event `domain.expiring`, with `domainState` as `expiring`, `expired` or `not_found`.

**Connections that this makes.** Only while an active `http` monitor has the option on and a
public domain name, Noct connects over `https` to:

- `data.iana.org`, at most once a week if it answers, for the list of registries. The answer is
  kept as `rdap-dns.json` in `DATA_DIR`.
- the RDAP server of the domain's registry, once a day for each domain. The request has the
  domain name and the version of Noct, nothing about you or your installation. The registry
  sees the IP address of your server, as with any request, and can pass Noct on to another
  server of its own.

After an error, Noct tries again after 1 hour, then 6 hours, then daily, or later if the server
asks for that.

Noct asks a registry only over `https`, and refuses to connect to a private, loopback or other
non-public address for a lookup, also when a public name points to one. The monitor's page then
shows the error, and the log has it once a day for each registry server. With a proxy in
`HTTPS_PROXY`, lookups go through the proxy, which resolves the names itself: Noct then refuses
only a private address, a name without a dot and a local name such as `nas.lan` or
`db.internal` written in the URL, so limit what the proxy can reach.

**To turn it off**, clear the option in each `http` monitor. Noct then makes none of these
connections. A paused monitor makes none either.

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
[public status page](#public-status-page):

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
[Move Noct to another machine](#move-noct-to-another-machine). `?secrets=true` includes the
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

**Incidents.** `GET /api/v1/incidents` lists [outages](#incidents), newest first. Filter with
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
| `noct_monitor_up` | gauge | 1 when the monitor's confirmed status is up, else 0. During maintenance it stays true to the checks: 0 while they fail. Absent while the latest check [could not reach Docker](#when-docker-is-unreachable). |
| `noct_monitor_maintenance` | gauge | 1 while the monitor is in a [maintenance window](#maintenance-windows), else 0. Use `noct_monitor_up == 0 and noct_monitor_maintenance == 0` to alert only outside them. |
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

## Security model

- **One admin.** Noct has a single admin user. The browser authenticates with an
  `HttpOnly`, `SameSite=Lax` session cookie.
- **What is public.** Without a login or key, Noct answers only the web UI's own files, login and
  setup, `/api/v1/healthz`, push URLs, which hold a token, and the
  [status page](#public-status-page) once you turn it on.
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
- **Secrets on disk.** Notification secrets (bot tokens, SMTP passwords, webhook keys,
  ntfy topics, tokens and passwords)
  are stored in plaintext in `monitor.db`, so protect that file, which is created with
  mode `0600`. The API returns these after they are saved only in an export with
  `secrets=true`, and hides other secrets, such as push tokens, from a read-only API key.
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
            │   │         docker/ │                       │
            │   │         memory/ │                       │
            │   │         disk/   │                       │
            │   ▼         metric) │                       │
            │ state machine ──▶ stats writer ──▶ SQLite   │
            │                     │  (single writer, WAL) │
            │                     ▼                       │
            │               notify queue ──▶ Discord,     │
            │                                 Telegram,   │
            │                                 ntfy,       │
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
| `internal/auth` | Passwords, sessions, API keys, the login rate limit and proxy settings |
| `internal/check` | One checker per monitor type |
| `internal/monitor` | Status state machine |
| `internal/runner`, `internal/scheduler` | Check scheduling and live monitor state |
| `internal/stats` | Heartbeat writer and rollups |
| `internal/notify` | Alert channels and the delivery queue |
| `internal/domain` | Domain expiry dates from the registries, and their alerts |
| `internal/docker` | Read-only Docker Engine API client |
| `internal/memory` | Memory readings of the host and containers |
| `internal/purge` | Retention job |
| `internal/realtime` | Sends live events to SSE clients |
| `internal/store` | SQLite access, migrations (goose) and generated queries |
| `internal/webui` | Serves the embedded web UI, also under a sub-path, and the public status page |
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
UI, at the root and under a sub-path. The race detector needs cgo and a C compiler.

Pushing a tag `vX.Y.Z` publishes a release: `.github/workflows/release.yml` runs GoReleaser
(`.goreleaser.yaml`), which builds the binaries and the multi-arch image. A tag such as
`v0.1.0-rc.1` makes a pre-release and does not move the image tag `latest`.

To report a vulnerability, see [`SECURITY.md`](SECURITY.md).

## License

Noct is licensed under the [Apache License 2.0](LICENSE). You may use, modify and
distribute it, commercially or not, provided that you:

- keep the copyright notice, the license text and the [NOTICE](NOTICE) file;
- state which files you changed.

The license also grants a patent license from each contributor. That patent license
ends for anyone who sues over patents in this work. The software is provided "as is",
without warranty.

Licenses of the third-party software in the binary are in
`licenses/THIRD-PARTY-NOTICES.txt` (in the image: `/licenses/THIRD-PARTY-NOTICES.txt`).
Run `make notices` after you change a Go or web dependency; CI fails when the file is out
of date.
