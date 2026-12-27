<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/static/brand/noct-full-dark.svg">
    <img src="web/static/brand/noct-full.svg" alt="Noct" width="180">
  </picture>
</p>

# Noct

**Know that your server has a problem before your users tell you.**

Noct is a self-hosted monitor for the person who runs a server alone. It watches your sites,
ports, cron jobs, certificates, domains, disks, memory and Docker containers, and alerts you on
Discord, Telegram, ntfy, email or a webhook. It is one program with one data directory: no
database server, no agent, no cloud account.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/images/overview-dark.webp">
    <img src=".github/images/overview-light.webp" width="900" alt="Noct's overview page. At the top, a list of what needs attention: a site that answers HTTP 503 and a container near its memory limit. Below are status counts, pinned monitors, response time and uptime.">
  </picture>
</p>

**[Quick start](#quick-start)** · **[Guide](#guide)** · **[Releases](https://github.com/FlukeJirayu/NOCT/releases)**

## Why Noct

- **One tool for the whole server.** Uptime checks, containers with their logs, memory history
  and a public status page are in the same place, so the page that says "down" also leads to
  the reason.
- **Alerts you can trust.** By default, a failed check is repeated before anyone is told. When
  Docker itself stops answering, you get one alert, not one for each container. Planned work goes
  in a maintenance window and stays quiet. Monitors whose alerts would reach nobody are marked.
- **Small enough to forget.** The image is a 9 MB download and runs as a non-root user, without a
  shell or package manager inside. An early version used about 25 MB of memory with 100 monitors
  checked every 60 s.
- **Easy to keep safe.** All state is in one directory. Noct writes a backup by itself before an
  upgrade that changes the database. An export file takes your monitors and channels to another
  machine.
- **Yours.** No telemetry and no account with us. Noct connects only to what you tell it to watch
  or notify, and to domain registries for [expiry dates](guide/monitors.md#domain-expiry), which you can turn off.
  The license is Apache 2.0.

## What it does

### Watches nine kinds of things

| You want to know that | Monitor type |
|---|---|
| A site or API answers, with the right status code and text | `http` |
| Its TLS certificate or domain name is not about to expire | `http`, as warnings |
| A port is open, a machine answers, a DNS record is right | `tcp`, `ping`, `dns` |
| Last night's backup or cron job really ran | `push` |
| A container, or a whole Compose project, runs and is healthy | `docker` |
| The server or a container is not running out of memory | `memory` |
| A disk is not filling up | `disk` |
| A GPU is not too hot, or any other Prometheus metric is within its limit | `metric` |

### Understands Docker

Point Noct at a read-only Docker socket proxy and it lists your containers by Compose project,
streams their logs, and charts their memory. Create a monitor for a whole project with one click,
or let Noct [create and remove monitors](guide/docker.md#automatic-monitors) as containers come and go. It sends
only `GET` requests to Docker, so it cannot start, stop or change anything.

<p align="center">
  <img src=".github/images/logs.webp" width="820" alt="The live log of a container, with warnings in yellow and errors in red, and controls for the time range, the level and a text filter.">
</p>

Every minute it also records memory use, so that you can see which container uses the most, which
one is near its limit, and which one [keeps growing](guide/docker.md#memory-readings).

<p align="center">
  <img src=".github/images/memory.webp" width="820" alt="The memory page: server RAM in use, the share of the containers, one container near its limit, and a chart of the last 24 hours.">
</p>

### Tells your users, too

Turn on the [public status page](guide/status-page.md#public-status-page) to show visitors which services work, with
90 days of uptime. You choose the services and the names. Addresses, container names, error
messages and response times never appear on it.

<p align="center">
  <img src=".github/images/status-page.webp" width="700" alt="The public status page: each service has its state, a bar for each of the last 90 days and its uptime.">
</p>

### And the rest

- **[Incidents](guide/alerts.md#incidents):** every outage of the past year, with its length, its cause and the
  channels that were told.
- **[Maintenance windows](guide/alerts.md#maintenance-windows):** once or every week, for chosen monitors, a tag
  or everything. The time does not count as downtime.
- **Fast to use:** live updates, search from any page with Ctrl+K, pinned monitors, and actions on
  many monitors at once.
- **Made for phones as well:** every page works on a small screen, in light and dark, in
  English and Thai.
- **[API first](guide/api.md#api-metrics-and-automation):** every UI action goes through a documented REST API
  ([`api/openapi.yaml`](api/openapi.yaml)). Scripts use an API key, which can be read-only, except
  for [a few operations](guide/api.md#api-metrics-and-automation) that need the browser session.
- **[Prometheus metrics](guide/api.md#metrics):** the state of your monitors and of Noct itself.

The pictures show made-up demo data.

## Quick start

You need a machine with Docker, `amd64` or `arm64`.

1. Start Noct:

   ```bash
   docker run -d --name noct --restart unless-stopped \
     -p 8080:8080 -v noct-data:/data -e TZ=Etc/UTC \
     ghcr.io/flukejirayu/noct:v0.2.0
   ```

2. Get the setup token from its log:

   ```bash
   docker logs noct 2>&1 | grep setup_token
   ```

3. Open `http://SERVER:8080`, and create the admin account with that token.
4. Under **Notifications**, add a channel and select **Send test**. Then add your first monitor
   under **Monitors**.

On a server that the internet can reach, put Noct behind
[a reverse proxy with HTTPS](guide/configuration.md#reverse-proxy-and-https) first. The [install guide](guide/install.md)
also covers Docker Compose, running without Docker, and building from source. To watch containers,
[connect Docker](guide/docker.md#docker-integration).

## Is it for you?

Noct fits one admin with one Docker host, such as a VPS or a home server. These are its limits:

- There is one admin user. Teams with roles are not supported.
- Noct reads the containers, the memory and the disks of one machine. It can check sites and
  ports anywhere.
- It runs as a single process and cannot alert while its own machine is down. Let something
  outside [watch Noct itself](guide/api.md#watching-noct-itself).
- It is not a metrics database. A `metric` monitor compares a value with a limit and does not
  chart it.
- It is below version 1.0, so a new minor version can change settings or the API. The
  [release notes](https://github.com/FlukeJirayu/NOCT/releases) say what to do.

## Guide

| Page | What is in it |
|---|---|
| [Install, upgrade and back up](guide/install.md) | Docker, Compose, binaries, upgrade, roll back, restore, moving to another machine |
| [Configuration and reverse proxy](guide/configuration.md) | Environment variables, HTTPS, serving under a sub-path |
| [What Noct can watch](guide/monitors.md) | Every monitor type, with examples for disks, GPUs and domains |
| [Alerts, incidents and maintenance](guide/alerts.md) | When an alert is sent, webhooks, ntfy, alert language, planned work |
| [Docker and memory](guide/docker.md) | Connecting Docker safely, automatic monitors, logs, memory alerts |
| [The status page](guide/status-page.md) | What visitors see, and a domain of its own |
| [API and metrics](guide/api.md) | API keys, export and import, Prometheus, watching Noct itself |
| [Security](guide/security.md) | What is public, what is protected, and where secrets are stored |
| [Architecture and development](guide/development.md) | How it works inside, building, tests, releases |

**Languages.** The web UI follows the browser's language until you pick one with the TH/EN
button. Alert messages have [their own setting](guide/alerts.md#language-of-alerts): English in a new
installation, Thai in one from before the setting existed. This README and the API are in English.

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
