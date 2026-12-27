# What Noct can watch

[← Back to the README](../README.md)

- [Monitor types](#monitor-types)
- [Disk monitors](#disk-monitors)
  - [Which path to use](#which-path-to-use)
- [Metric monitors](#metric-monitors)
  - [Example: NVIDIA GPU](#example-nvidia-gpu)
- [Domain expiry](#domain-expiry)

## Monitor types

| Type | Passes when | Notes |
|---|---|---|
| `http` | The status code is in the accepted list (default `200-299`) and the optional keyword is in the body (or absent, when inverted) | GET, HEAD or POST. Custom headers, up to 20 redirects, optional TLS verification skip. Alerts when the certificate has 21, 14 and 7 days left, and before the [domain name expires](#domain-expiry). |
| `tcp` | A connection opens within the timeout | |
| `ping` | ICMP echo replies arrive | Uses unprivileged ICMP sockets. See [Ping in containers](security.md#ping-in-containers). |
| `dns` | The name resolves, and matches the expected value if one is set | A, AAAA, CNAME, MX, TXT and NS records. Optional custom resolver. |
| `push` | A signal arrives at `/api/v1/push/{token}` within the interval | For cron jobs and backups. `?status=down` marks the monitor down immediately. |
| `docker` | Every selected container is running, and its healthcheck (if any) is healthy | One container or a group of up to 50. See [Docker integration](docker.md#docker-integration). |
| `memory` | The host, or every selected container, uses less memory than the threshold | In percent or MB. See [Memory alerts](docker.md#memory-alerts). |
| `disk` | The filesystem at a path is not fuller than the threshold | In percent, counted like `df`. A container needs an extra mount only for another disk. See [Disk monitors](#disk-monitors). |
| `metric` | One metric from a Prometheus exporter is not above, or not below, the threshold | See [Metric monitors](#metric-monitors). |

Every type has the same scheduling settings:

- Check interval: 20 s to 24 h.
- A separate retry interval while the monitor is pending.
- Timeout. Push monitors do not use it.
- Number of retries before the monitor counts as down.
- Re-alert every N checks while down.
- Invert: treat a passing check as a failure.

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
