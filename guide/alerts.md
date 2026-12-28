# Alerts, incidents and maintenance

[← Back to the README](../README.md)

- [How a check becomes an alert](#how-a-check-becomes-an-alert)
  - [Incidents](#incidents)
- [Maintenance windows](#maintenance-windows)
- [Language of alerts](#language-of-alerts)
- [ntfy](#ntfy)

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
  Docker, not one per container. See [When Docker is unreachable](docker.md#when-docker-is-unreachable).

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
| `domain.expiring` | The registration of a domain has 30, 14, 7 or 1 days left, has expired, or is no longer known to the registry. `domainState` says which. See [Domain expiry](monitors.md#domain-expiry). |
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
| Docker cannot be reached | Stays open until Docker says that the containers run again. No new incident starts for the monitors that [cannot be checked](docker.md#when-docker-is-unreachable). |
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
  too, and so is one that Noct [created for a container](docker.md#automatic-monitors). A window whose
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
| Docker cannot be reached | Shows `Maintenance`. The channels of the monitor hear of it only if it [goes on after the window](docker.md#when-docker-is-unreachable). |
| Incidents | None starts. |
| Uptime | A check inside the window counts as neither up nor down, whether it passes or fails, and its response time is not in the averages. For a 10-minute or 1-hour period that is only partly in a window, the checks outside it decide. A period with no other checks has no uptime. |
| Paused monitors | Stay paused. |

**When the window ends**, Noct checks the monitors at once, with the retry count at zero. One that
still fails goes down after its usual retries, so with 0 retries the alert comes a few seconds
after the end. With retries, it also takes that many retry intervals. It is sent once per
channel. If the monitor was already down before the window, the same incident goes on and there
is no second down alert. A push monitor gets one full interval to send its next signal.
Noct runs at most 50 checks at the same time, and 50 more of docker monitors, also at the end of a window, so with many slow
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
[export file](install.md#move-noct-to-another-machine).

## Language of alerts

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

## ntfy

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
