# The status page

[← Back to the README](../README.md)

- [Public status page](#public-status-page)
  - [A domain of its own](#a-domain-of-its-own)

## Public status page

One page that customers or teammates can open without logging in. It shows whether the services
that you choose work, and nothing about how or where they run. It is off until you turn it on.

1. Open **Status page** in the menu and enter a title.
2. Add monitors. Give each one a **display name**, and a group if you want headings. Noct leaves
   the display name empty on purpose: the name of a monitor can say more than visitors should know.
3. Tick **Publish the status page** and save. The page is at `/status`, for example
   `https://status.example.com/status`, or `https://example.com/noct/status` under a
   [sub-path](configuration.md#serving-under-a-sub-path).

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
  [created for a container](docker.md#automatic-monitors) and deletes with it.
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
They are not in the [export file](install.md#move-noct-to-another-machine).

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
