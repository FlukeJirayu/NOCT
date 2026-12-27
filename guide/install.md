# Install, upgrade and back up

[← Back to the README](../README.md)

- [Quick start](#quick-start)
  - [1. Start Noct](#1-start-noct)
  - [2. Create the admin account](#2-create-the-admin-account)
  - [3. Get a first alert](#3-get-a-first-alert)
  - [Run a binary without Docker](#run-a-binary-without-docker)
  - [Build from source](#build-from-source)
- [Upgrade](#upgrade)
- [Roll back](#roll-back)
- [Backup](#backup)
  - [Automatic backup before an upgrade](#automatic-backup-before-an-upgrade)
  - [Restore](#restore)
- [Move Noct to another machine](#move-noct-to-another-machine)

## Quick start

You need a machine with Docker. The image is for `linux/amd64` and `linux/arm64`.

### 1. Start Noct

With `docker run`:

```bash
docker run -d --name noct --restart unless-stopped \
  -p 8080:8080 -v noct-data:/data -e TZ=Etc/UTC \
  ghcr.io/flukejirayu/noct:v0.2.0
```

Or with Docker Compose: save [`deploy/compose.yaml`](../deploy/compose.yaml) in an empty
directory, then start it there. The container and the volume get the same names as above, so
the other commands in this guide work for both.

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
[API, metrics and automation](api.md#api-metrics-and-automation).

### 2. Create the admin account

Setup asks for a setup token, so that a stranger who reaches the page first cannot become
the admin. Noct writes the token to its log each time it starts with no user:

```bash
docker logs noct 2>&1 | grep setup_token
```

Open `http://SERVER:8080`, choose a username and a password, and enter the last token shown.
Setup works only once, while no user exists. A restart before setup makes a new token.

On a server that the internet can reach, do not stay on plain `http`: see
[Reverse proxy and HTTPS](configuration.md#reverse-proxy-and-https).

### 3. Get a first alert

1. Open **Notifications** and select **Add channel**. Choose Discord, Telegram, ntfy,
   Email or Webhook, and fill in its fields ([ntfy](alerts.md#ntfy) is explained below). Leave **Attach to new monitors automatically** ticked,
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

Install the tools listed under [Development](development.md#development), then:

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

**When `PUBLIC_URL` is `https`:** v0.2.0 and later refuse a login that did not arrive
over `https`. That includes `http://localhost`, an SSH tunnel to the port of Noct, and scripts
that log in over `http`: use the `https` address, or an existing API key in scripts. Before you upgrade, check that the reverse proxy sends
`X-Forwarded-Proto: https` (nginx and Apache do not do so by themselves) and that
`TRUSTED_PROXIES` has its address. Otherwise nobody can log in after the upgrade, although
browsers that are logged in stay so. Steps 3 and 4 of
[Reverse proxy and HTTPS](configuration.md#reverse-proxy-and-https) show how, and what to do if you are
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
holds the same secrets as the database (see [Security model](security.md#security-model)); Noct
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
| | [Maintenance windows](alerts.md#maintenance-windows) and the [status page](status-page.md#public-status-page). Create them again on the new machine |
| | The [language of alerts](alerts.md#language-of-alerts), and settings from environment variables, such as `PUBLIC_URL` |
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

A [read-only API key](api.md#api-metrics-and-automation) gets less: only the scheme, host and port of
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

The same is in the API, see [Export and import](api.md#api-metrics-and-automation).
