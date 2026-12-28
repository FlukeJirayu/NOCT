# Docker and memory

[← Back to the README](../README.md)

- [Docker integration](#docker-integration)
  - [When Docker is unreachable](#when-docker-is-unreachable)
  - [Automatic monitors](#automatic-monitors)
- [Memory readings](#memory-readings)
  - [Memory alerts](#memory-alerts)

## Docker integration

With `DOCKER_HOST` set, Noct adds:

- **Monitor type `docker`.** It checks one container or a group of up to 50. It refers
  to containers by **name**, not id, so the monitor survives a redeploy. The check fails
  when any of its containers is:
  - stopped, missing or paused;
  - unhealthy, or its healthcheck is still starting;
  - restarted since the previous check, which catches crash loops fast enough to look
    "running" at every check.
- **Containers page.** Lists every container with its state and health, grouped by Compose
  project or one by one. Projects start folded, and each one's header counts its containers
  that need a look or have stopped. Search by name or image, and filter by state (running,
  warning, stopped) or by project; a search or filter unfolds what it finds. From there you can open a container's log, or create a monitor
  for one container.
- **One monitor per project.** On the Containers page, "Add group monitor" in a project's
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
[`deploy/compose.yaml`](../deploy/compose.yaml) contains this setup as commented lines:

```yaml
services:
  docker-proxy:
    image: tecnativa/docker-socket-proxy
    environment: { CONTAINERS: 1 } # GET /containers/* only; POST stays off
    volumes: ["/var/run/docker.sock:/var/run/docker.sock:ro"]
  noct:
    image: ghcr.io/flukejirayu/noct:v0.3.0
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

**During a [maintenance window](alerts.md#maintenance-windows)** a docker monitor without an answer shows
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
  on the Containers page.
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
