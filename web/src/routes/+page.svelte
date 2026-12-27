<script lang="ts" module>
	import type { PageProps } from './$types';

	// Docker's last answer, kept while the user is on another page: the overview is then as
	// tall as before when they come back, so the browser can return to the same place.
	let lastDocker: Awaited<PageProps['data']['containers']> | undefined;
</script>

<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import CalendarClock from '@lucide/svelte/icons/calendar-clock';
	import Circle from '@lucide/svelte/icons/circle';
	import Activity from '@lucide/svelte/icons/activity';
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import CirclePause from '@lucide/svelte/icons/circle-pause';
	import CircleQuestionMark from '@lucide/svelte/icons/circle-question-mark';
	import CircleX from '@lucide/svelte/icons/circle-x';
	import HeartPulse from '@lucide/svelte/icons/heart-pulse';
	import Pin from '@lucide/svelte/icons/pin';
	import Plus from '@lucide/svelte/icons/plus';
	import Wrench from '@lucide/svelte/icons/wrench';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { api } from '#lib/api/client.js';
	import { certText, expiringCerts } from '#lib/certs.js';
	import { Causes, causeText, spanText } from '#lib/causes.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import MetricCard from '#lib/components/metric-card.svelte';
	import ProjectCards from '#lib/components/project-cards.svelte';
	import RamBar from '#lib/components/ram-bar.svelte';
	import RangePicker from '#lib/components/range-picker.svelte';
	import Sparkline from '#lib/components/sparkline.svelte';
	import StatTile from '#lib/components/stat-tile.svelte';
	import StatusGrid from '#lib/components/status-grid.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import { containerKind } from '#lib/containers.js';
	import { daysAgo, expiringDomains } from '#lib/domains.js';
	import { durationParts } from '#lib/incidents.js';
	import { formatBytes, nearLimit } from '#lib/memory.js';
	import { pinnedShown, shownStatus } from '#lib/monitor-list.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { keepSlots, ramSegments, TOP } from '#lib/ram-bar.js';
	import { shortTime } from '#lib/short-time.js';
	import type { Cell } from '#lib/status-grid.js';
	import { statusLook } from '#lib/status-look.js';
	import {
		ramTrend,
		responseScale,
		sparkRange,
		splitPartial,
		uptimeScale,
		verdict
	} from '#lib/trend.js';
	import { locale, t } from '#lib/strings.js';

	type Change = components['schemas']['RecentChange'];
	type Overview = components['schemas']['Overview'];

	let { data }: PageProps = $props();
	let answer = $state.raw(lastDocker);
	let dockerStale = $state(false); // the last refresh failed, so an older list is shown
	$effect(() => {
		let current = true;
		void data.containers.then((d) => {
			if (!current) return;
			dockerStale = !d.items && !d.off && !!answer?.items;
			if (!dockerStale) answer = lastDocker = d;
		});
		return () => (current = false);
	});
	// Undefined until the first answer, unless the RAM reading already says there is no Docker.
	const docker = $derived(
		answer ?? (data.memory?.docker === 'off' ? { items: null, off: true } : undefined)
	);
	async function retryDocker() {
		await invalidate('app:memory');
		await data.containers;
	}
	const dockerContainers = $derived(docker?.items ?? null);
	const L = t.overview;
	const MINUTE = 60_000;
	const dayClock = new Intl.DateTimeFormat(locale, {
		day: 'numeric',
		month: 'short',
		hour: '2-digit',
		minute: '2-digit'
	});

	const up = $derived(monitors.items.filter((m) => shownStatus(m) === 'up').length);
	const unknownCount = $derived(monitors.items.filter((m) => shownStatus(m) === 'unknown').length);
	const troubled = $derived(
		monitors.items
			.filter((m) => ['down', 'pending'].includes(shownStatus(m)))
			.toSorted((a, b) => a.status.localeCompare(b.status) || a.name.localeCompare(b.name, locale))
	);

	const pins = $derived(pinnedShown(monitors.items, locale));

	let recent = $state<Change[] | null>(null);
	let end = $state(Date.now()); // the time of that answer, for how long a problem has lasted
	let changesFailed = $state(false);
	let changesRequest = 0;

	async function loadChanges() {
		const mine = ++changesRequest;
		const now = Date.now();
		const { data: latest } = await api
			.GET('/changes', { params: { query: { limit: 8 } } })
			.catch(() => ({ data: undefined }));
		if (mine !== changesRequest) return;
		changesFailed = !latest;
		if (!latest) return;
		recent = latest.items;
		end = now;
	}

	// One clock for every time in the list of events.
	let now = $state(Date.now());
	$effect(() => {
		const timer = setInterval(() => (now = Date.now()), 10_000);
		return () => clearInterval(timer);
	});
	const certs = $derived(expiringCerts(monitors.items, now));
	const CERTS = 5; // rows until all are asked for
	let allCerts = $state(false);
	const fullTime = new Intl.DateTimeFormat(locale, { dateStyle: 'full', timeStyle: 'medium' });
	// Events have no id. The number at the end keeps the key unique should two be identical.
	const eventId = (c: Change) => `${c.monitorId} ${c.time} ${c.previousStatus} ${c.status}`;
	const events = $derived(
		(recent ?? []).map((c, i, all) => ({
			...c,
			key: `${eventId(c)} ${all.slice(0, i).filter((o) => eventId(o) === eventId(c)).length}`,
			ago: shortTime(c.time, now)
		}))
	);

	// The range lives in the URL. A value it cannot have counts as not set.
	const ranges: Overview['range'][] = ['24h', '7d', '30d'];
	const range = $derived(ranges.find((r) => r === page.url.searchParams.get('range')) ?? '24h');
	const setRange = (r: Overview['range']) =>
		void goto(resolve(r === '24h' ? '/' : `/?range=${r}`), { replace: true, reset: false });

	let overview = $state<Overview | null>(null); // kept when a later request fails
	let overviewFailed = $state(false);
	let overviewBusy = $state(false);
	let overviewRequest = 0;

	async function loadOverview() {
		const mine = ++overviewRequest;
		overviewBusy = true;
		const { data: latest } = await api
			.GET('/overview', { params: { query: { range } } })
			.catch(() => ({ data: undefined }));
		if (mine !== overviewRequest) return;
		overviewBusy = false;
		overviewFailed = !latest;
		if (latest) overview = latest;
	}
	$effect(() => {
		void range;
		untrack(() => void loadOverview());
	});
	// Take a value that is not a choice, or is the default, out of the address.
	$effect(() => {
		const given = page.url.searchParams.getAll('range');
		if (page.route.id === '/' && given.length && (range === '24h' || given.length > 1))
			setRange(range);
	});

	function refresh() {
		void loadChanges();
		void loadOverview();
	}

	// Again a second after monitors change status, so that many at once make one request, and
	// each minute so old outages drop out.
	const statuses = $derived(monitors.items.map((m) => `${m.id}:${m.status}`).join());
	let first = true;
	$effect(() => {
		void statuses;
		if (first) {
			first = false;
			void loadChanges();
			return;
		}
		const timer = setTimeout(refresh, 1000);
		return () => clearTimeout(timer);
	});
	$effect(() => {
		const timer = setInterval(() => {
			if (document.hidden) return;
			void invalidate('app:memory');
			refresh();
		}, MINUTE);
		return () => clearInterval(timer);
	});

	const causes = new Causes();
	const troubledKey = $derived(troubled.map((m) => `${m.id}:${m.status}`).join());
	$effect(() => {
		void troubledKey; // not on every beat
		return untrack(() => causes.load(troubled));
	});
	const length = (from: string) => spanText(from, end);
	const lastChecked = $derived(
		monitors.items.reduce((max, m) => Math.max(max, Date.parse(m.lastCheckedAt ?? '') || 0), 0)
	);
	const dateOnly = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' });
	const seconds = new Intl.DateTimeFormat(locale, { timeStyle: 'medium' });

	const memory = $derived(data.memory);
	const host = $derived(memory?.host ?? null);
	const ram = $derived(host ? ramTrend(data.ramHistory, host.totalBytes, Date.now()) : null);
	const containers = $derived(memory?.containers ?? []);
	const heavy = $derived(containers.filter((c) => c.growth || nearLimit(c)));
	const downCount = $derived(troubled.filter((m) => m.status === 'down').length);
	const noMonitors = $derived(monitors.loaded && monitors.items.length === 0);
	const noChannel = $derived(!noMonitors && data.channels?.length === 0);
	const domains = $derived(expiringDomains(monitors.items));
	const expiring = $derived(certs.length + domains.length);
	const problems = $derived(
		troubled.length + expiring + heavy.length + (noChannel ? 1 : 0) + (unknownCount ? 1 : 0)
	);
	const warnCount = $derived(problems - downCount - expiring - (unknownCount ? 1 : 0));

	const M = L.metrics;
	// The cards name the range of the numbers on screen: after a new choice that is the old one
	// until the answer is here.
	const shown = $derived(overview?.range ?? range);
	const span = $derived(t.detail.ranges[shown]);
	const switching = $derived(overviewBusy && shown !== range);
	const per = $derived(M.per((overview?.bucketSeconds ?? 0) / 3600));
	const overviewLoading = $derived(!overview && !overviewFailed);
	const overviewError = $derived(
		!overviewFailed || switching
			? ''
			: !overview
				? M.failed
				: shown !== range
					? M.otherRange(span)
					: M.stale
	);
	const overviewMessage = $derived(!overview && overviewFailed ? t.detail.loadFailed : undefined);
	const response = $derived(overview?.points.map((p) => p.avgResponseMs) ?? []);
	const uptime = $derived(overview?.points.map((p) => p.uptime) ?? []);
	const partial = $derived(overview?.points.map((p) => p.partial) ?? []);
	// Under a number that covers less than the range: when Noct has no data from the first point.
	const sinceText = $derived.by(() => {
		const from = Date.parse(overview?.dataFrom ?? '');
		return overview && from >= Date.parse(overview.points[1].time)
			? (text: string) => M.since(text, dayClock.format(from))
			: (text: string) => text;
	});
	const responseDelta = $derived.by(() => {
		const n = overview?.change.avgResponseMs ?? null;
		if (n === null) return null;
		const v = verdict(n, 'lower');
		const ms = t.monitor.ms(Math.abs(n));
		return {
			n,
			text: v === 'same' ? L.delta.none : v === 'better' ? L.delta.faster(ms) : L.delta.slower(ms),
			basis: L.delta.basis(span),
			label: L.delta.sameMonitors(span)
		};
	});
	const uptimeDelta = $derived.by(() => {
		const n = overview?.change.uptime ?? null;
		if (n === null) return null;
		const v = verdict(n, 'higher');
		return {
			n,
			text: v === 'same' ? L.delta.none : L.delta.points(n),
			basis: L.delta.basis(span),
			label: `${v === 'same' ? '' : `${L.delta[v]}, `}${L.delta.sameMonitors(span)}`
		};
	});
	// Why there is a dash in place of a number.
	const noUptime = $derived(noMonitors ? t.home.empty : M.noResults);
	const noResponse = $derived(
		noMonitors
			? t.home.empty
			: monitors.loaded && !monitors.items.some((m) => m.type === 'http')
				? M.noHttp
				: M.noResponse
	);

	const O = L.outages;
	const outages = $derived(overview?.outages);
	const outageDelta = $derived.by(() => {
		if (!outages?.comparable) return null;
		const n = outages.comparable.count - outages.comparable.previousCount;
		return {
			n,
			text: n ? L.delta.count(n) : L.delta.none,
			basis: L.delta.basis(span),
			label: L.delta.sameMonitors(span)
		};
	});
	const outageBars = $derived.by(() => {
		if (!overview) return [];
		const { points, bucketSeconds } = overview;
		const busiest = Math.max(4, ...points.map((p) => p.outages)); // one alone is a short bar
		return points.map((p) => {
			const from = Date.parse(p.time);
			const time = dayClock.formatRange(from, from + bucketSeconds * 1000);
			const when = !p.partial ? time : p === points[0] ? O.cut(time) : O.soFar(time);
			const empty = p.uptime === null && !p.outages; // no checks, so no news is not good news
			return {
				title: empty ? O.barNoData(when) : O.bar(when, p.outages),
				height: p.outages ? Math.max(20, pct(p.outages, busiest)) : 0,
				empty,
				partial: p.partial
			};
		});
	});

	const T = L.tiles;

	// Problems first, then by name, so the squares that matter are where the eye starts.
	const rank = { down: 0, pending: 1, unknown: 2, maintenance: 3, up: 4, idle: 5 };
	const sorted = (cells: Cell[]) =>
		cells.toSorted(
			(a, b) => rank[a.state] - rank[b.state] || a.label.localeCompare(b.label, locale)
		);
	const monitorCells = $derived(
		sorted(
			monitors.items.map((m) => {
				const status = shownStatus(m);
				return {
					key: String(m.id),
					href: resolve('/monitors/[id]', { id: String(m.id) }),
					label: L.health.cell(m.name, status === 'unknown' ? t.bar.unknown : t.status[status]),
					state: status === 'paused' ? ('idle' as const) : status
				};
			})
		)
	);
	// A stopped container is grey, not red: a job that finished is not an outage. Red comes
	// from a monitor that watches the container.
	function containerCell(c: NonNullable<typeof dockerContainers>[number]) {
		const kind = containerKind(c);
		// Running but near its memory limit or growing: the same warning the list above gives.
		const warn = kind === 'up' && heavy.some((h) => h.name === c.name);
		return {
			label: L.health.cell(c.name, warn ? L.warn : c.status || c.state),
			state: warn ? ('pending' as const) : kind === 'paused' ? ('idle' as const) : kind
		};
	}
	const containerCells = $derived(
		dockerContainers &&
			sorted(
				dockerContainers.map((c) => ({
					key: c.name,
					href: resolve('/containers/[name]', { name: c.name }),
					...containerCell(c)
				}))
			)
	);
	// One legend for both grids: only the states on screen, each with its icon and count.
	const legend = $derived(
		(
			[
				['up', CircleCheck, 'text-status-up', t.status.up],
				['down', CircleX, 'text-status-down', t.status.down],
				['pending', TriangleAlert, 'text-status-pending', L.warn],
				['unknown', CircleQuestionMark, 'text-status-unknown', t.status.unknown],
				// Not all that are in maintenance: one that passes is up here.
				['maintenance', Wrench, 'text-status-maintenance', L.health.planned],
				['idle', CirclePause, 'text-status-paused', L.health.idle]
			] as const
		)
			.map(([state, icon, cls, word]) => ({
				icon,
				cls,
				word,
				n: [...monitorCells, ...(containerCells || [])].filter((c) => c.state === state).length
			}))
			.filter((l) => l.n > 0)
	);
	const typeCounts = $derived(
		(Object.keys(t.typeShort) as (keyof typeof t.typeShort)[])
			.map((type) => ({ type, n: monitors.items.filter((m) => m.type === type).length }))
			.filter((c) => c.n > 0)
	);
	const pausedCount = $derived(monitors.items.filter((m) => m.status === 'paused').length);
	const pendingCount = $derived(troubled.length - downCount);
	const failingPlanned = $derived(monitors.counts.maintenance);
	// Paused monitors, and those that fail during maintenance, do not count against health.
	const active = $derived(monitors.counts.active);
	const health = $derived(monitors.loaded && active ? Math.floor((up * 100) / active) : null);
	const warnText = $derived(
		[pendingCount && T.pending(pendingCount), heavy.length && T.containers(heavy.length)]
			.filter(Boolean)
			.join(' · ') || T.nothing
	);
	const downNames = $derived(troubled.filter((m) => m.status === 'down').map((m) => m.name));
	const downText = $derived(
		downNames.length === 0 ? T.nothing : downNames.length === 1 ? downNames[0] : downNames[0]
	);
	const downTail = $derived(downNames.length > 1 ? T.more(downNames.length - 1) : undefined);

	// Shown while there are no monitors, so nothing can be attached yet. done is undefined
	// when the channels could not be loaded.
	const steps = $derived([
		{
			href: resolve('/monitors/new'),
			title: L.start.monitor,
			body: L.start.monitorBody,
			done: false
		},
		{
			href: resolve('/notifications'),
			title: L.start.channel,
			body: L.start.channelBody,
			done: data.channels ? data.channels.length > 0 : undefined
		},
		{ href: resolve('/monitors'), title: L.start.attach, body: L.start.attachBody, done: false }
	]);

	const pct = (n: number, of: number) => (of > 0 ? (n / of) * 100 : 0);
	const hostPct = $derived(host ? Math.round(pct(host.usedBytes, host.totalBytes)) : 0);
	// Not reactive: only the next reading needs to know which colours were in use.
	let ramSlots: string[] = [];
	const ramBar = $derived.by(() => {
		ramSlots = keepSlots(ramSlots, containers);
		return ramSegments(containers, host, ramSlots);
	});
	const ramNote = $derived(
		!host ? L.ram.onlyContainers : ramBar.approximate ? L.ram.approximate : undefined
	);
	const ramParts = $derived(
		ramBar.parts.map((s) => {
			const label =
				s.kind === 'container'
					? s.name
					: s.kind === 'others'
						? L.ram.others(containers.length - TOP)
						: s.kind === 'outside'
							? t.memory.other
							: L.ram.free;
			const size = formatBytes(s.bytes);
			const percent = host && L.ram.percent(pct(s.bytes, host.totalBytes));
			return {
				...s,
				label,
				size,
				percent,
				title: [label, size, percent].filter(Boolean).join(' · ')
			};
		})
	);
	const monitorUrl = (id: number) => resolve('/monitors/[id]', { id: String(id) });
</script>

{#snippet warn(text: string, Icon = TriangleAlert)}
	<span class="inline-flex items-center gap-1 text-sm font-medium text-status-pending">
		<Icon class="size-4" aria-hidden="true" />{text}
	</span>
{/snippet}

<main class="page">
	<PageHeader
		title={L.title}
		subtitle={lastChecked ? L.lastChecked(seconds.format(lastChecked)) : undefined}
	>
		<Button href={resolve('/monitors/new')}><Plus />{t.monitor.add}</Button>
	</PageHeader>

	{#if noMonitors}
		<section aria-labelledby="start" class="overflow-hidden panel">
			<h2 id="start" class="px-4 py-4 font-semibold sm:px-4.5">{L.start.title}</h2>
			<ol>
				{#each steps as step, i (step.href)}
					<li class="border-t">
						<a
							href={step.href}
							class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-1 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
						>
							<span class="min-w-0 flex-[1_1_16rem]">
								<span class="block font-semibold">{i + 1}. {step.title}</span>
								<span class="block text-sm text-muted-foreground">{step.body}</span>
							</span>
							{#if step.done !== undefined}
								<span
									class="inline-flex items-center gap-1 text-sm {step.done
										? 'font-medium text-status-up'
										: 'text-muted-foreground'}"
								>
									{#if step.done}<CircleCheck class="size-4" aria-hidden="true" />{L.start.done}
									{:else}<Circle class="size-4" aria-hidden="true" />{L.start.todo}{/if}
								</span>
							{/if}
							<ArrowRight class="size-4 text-primary" aria-hidden="true" />
						</a>
					</li>
				{/each}
			</ol>
		</section>
	{/if}

	<!-- First on the page: what is wrong, why, and since when. One line when nothing is. -->
	{#if !noMonitors || problems}
		<section aria-labelledby="attention" class="overflow-hidden panel">
			{#if !monitors.loaded && monitors.failed}
				<h2 id="attention" class="sr-only">{L.attention}</h2>
				<LoadFailed
					text={t.home.loadFailed}
					detail={t.errors.pageFailedBody}
					onretry={() => monitors.refetch()}
				/>
			{:else if !monitors.loaded}
				<h2 id="attention" class="px-4 py-4 font-semibold sm:px-4.5">{L.attention}</h2>
				<p class="px-4 pb-4 text-sm text-muted-foreground sm:px-4.5">{t.home.loading}</p>
			{:else if problems === 0 && monitors.old}
				<h2 id="attention" class="sr-only">{L.attention}</h2>
				<p class="flex px-4 py-4 text-sm sm:px-4.5">{@render warn(t.home.stale)}</p>
			{:else if problems === 0}
				<h2 id="attention" class="sr-only">{L.attention}</h2>
				<p class="flex items-center gap-2 px-4 py-4 text-sm sm:px-4.5">
					<CircleCheck class="size-4 text-status-up" aria-hidden="true" />{failingPlanned
						? L.restGood
						: L.allGood}
				</p>
			{:else}
				<div class="flex flex-wrap items-center justify-between gap-2 px-4 py-4 sm:px-4.5">
					<h2 id="attention" class="font-semibold">
						{L.attention}
						<span class="font-normal text-muted-foreground">
							{L.items(problems)}
						</span>
					</h2>
					<p class="flex flex-wrap gap-x-4 gap-y-1">
						{#if downCount}
							<span class="inline-flex items-center gap-1 text-sm font-medium text-status-down">
								<CircleX class="size-4" aria-hidden="true" />{t.status.down}
								{downCount}
							</span>
						{/if}
						{#if unknownCount}
							<span class="inline-flex items-center gap-1 text-sm font-medium text-status-unknown">
								<CircleQuestionMark class="size-4" aria-hidden="true" />{t.status.unknown}
								{unknownCount}
							</span>
						{/if}
						{#if warnCount}{@render warn(`${L.warn} ${warnCount}`)}{/if}
						{#if expiring}{@render warn(`${L.expiry} ${expiring}`, CalendarClock)}{/if}
					</p>
				</div>
				<ul>
					{#each troubled as m (m.id)}
						<li class="border-t">
							<a
								href={monitorUrl(m.id)}
								class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								<span class="w-24 shrink-0"><StatusBadge status={m.status} /></span>
								<span class="min-w-0 flex-[1_1_18rem]">
									<span class="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
										<span class="font-semibold wrap-anywhere">{m.name}</span>
										<span class="truncate text-[0.8125rem] text-muted-foreground" title={m.target}>
											{t.typeShort[m.type]} · {m.target}
										</span>
									</span>
									{#if causes.of(m)}
										<span
											class="block break-words {m.status === 'down'
												? 'text-status-down'
												: 'text-status-pending'}"
										>
											{causeText(causes.of(m)?.message ?? L.noReason)}
										</span>
									{/if}
								</span>
								<span class="flex-[0_1_14rem] text-[0.8125rem] text-muted-foreground">
									{#if causes.of(m)}
										{L.since(
											t.status[m.status],
											length(causes.of(m)?.time ?? ''),
											dayClock.format(new Date(causes.of(m)?.time ?? 0))
										)}
									{/if}
								</span>
								<span class="flex items-center gap-1 text-[0.8125rem] whitespace-nowrap text-link">
									{L.seeCause}<ArrowRight class="size-3.5" aria-hidden="true" />
								</span>
							</a>
						</li>
					{/each}
					{#if unknownCount}
						<li class="border-t">
							<a
								href={resolve('/containers')}
								class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								<span class="w-24 shrink-0"><StatusBadge status="unknown" /></span>
								<span class="min-w-0 flex-[1_1_18rem]">
									<span class="block font-semibold">{L.noDocker}</span>
									<span class="block text-status-unknown">{L.noDockerBody(unknownCount)}</span>
								</span>
								<span class="flex items-center gap-1 text-[0.8125rem] whitespace-nowrap text-link">
									{L.seeContainers}<ArrowRight class="size-3.5" aria-hidden="true" />
								</span>
							</a>
						</li>
					{/if}
					{#if noChannel}
						<li class="border-t">
							<a
								href={resolve('/notifications')}
								class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								<span class="w-24 shrink-0"><StatusBadge status="warning" /></span>
								<span class="min-w-0 flex-[1_1_18rem]">
									<span class="block font-semibold">{L.noChannel}</span>
									<span class="block text-status-pending">{L.noChannelBody}</span>
								</span>
								<span class="flex items-center gap-1 text-[0.8125rem] whitespace-nowrap text-link">
									{t.notify.add}<ArrowRight class="size-3.5" aria-hidden="true" />
								</span>
							</a>
						</li>
					{/if}
					{#each certs.slice(0, allCerts ? undefined : CERTS) as { m, days, expiresAt } (m.id)}
						<li class="border-t">
							<a
								href={monitorUrl(m.id)}
								class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								<span class="w-24 shrink-0">
									<StatusBadge status="warning" text={L.expiry} icon={CalendarClock} />
								</span>
								<span class="min-w-0 flex-[1_1_18rem]">
									<span class="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
										<span class="font-semibold wrap-anywhere">{m.name}</span>
										<span class="truncate text-[0.8125rem] text-muted-foreground" title={m.target}>
											{t.typeShort[m.type]} · {m.target}
										</span>
									</span>
									<span class="block text-status-pending">{certText(days, L.cert)}</span>
								</span>
								<span
									class="flex-[0_1_10rem] text-[0.8125rem] text-muted-foreground sm:flex-[0_1_14rem]"
								>
									{L.expiryDate(dateOnly.format(new Date(expiresAt)))}
								</span>
								<span class="flex items-center gap-1 text-[0.8125rem] whitespace-nowrap text-link">
									{L.seeMonitor}<ArrowRight class="size-3.5" aria-hidden="true" />
								</span>
							</a>
						</li>
					{/each}
					{#if certs.length > CERTS}
						<li class="border-t">
							<button
								type="button"
								aria-expanded={allCerts}
								onclick={() => (allCerts = !allCerts)}
								class="flex min-h-11 w-full items-center gap-1 px-4 py-2 text-[0.8125rem] text-link -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								{allCerts ? L.fewerCerts : L.moreCerts(certs.length - CERTS)}
							</button>
						</li>
					{/if}
					{#each domains as d (d.name)}
						<li class="border-t">
							<a
								href={monitorUrl(d.monitors[0].id)}
								class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								<span class="w-24 shrink-0">
									<StatusBadge status="warning" text={L.expiry} icon={CalendarClock} />
								</span>
								<span class="min-w-0 flex-[1_1_18rem]">
									<span class="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
										<span class="font-semibold wrap-anywhere">{d.name}</span>
										<span
											class="truncate text-[0.8125rem] text-muted-foreground"
											title={d.monitors.map((m) => m.name).join(', ')}
										>
											{d.monitors.map((m) => m.name).join(', ')}
										</span>
									</span>
									<span class="block text-status-pending">
										{d.phase === 'left'
											? L.domainExpires(d.daysLeft)
											: d.phase === 'expired'
												? L.domainExpired(daysAgo(d.daysLeft))
												: d.phase === 'checking'
													? L.domainChecking
													: L.domainMissing}
									</span>
								</span>
								<span
									class="flex-[0_1_10rem] text-[0.8125rem] text-muted-foreground sm:flex-[0_1_14rem]"
								>
									{(d.phase === 'missing' ? L.domainLastDate : L.expiryDate)(
										dateOnly.format(new Date(d.expiresAt))
									)}
								</span>
								<span class="flex items-center gap-1 text-[0.8125rem] whitespace-nowrap text-link">
									{L.seeMonitor}<ArrowRight class="size-3.5" aria-hidden="true" />
								</span>
							</a>
						</li>
					{/each}
					{#each heavy as c (c.name)}
						<li class="border-t">
							<a
								href={resolve('/containers/[name]', { name: c.name })}
								class="flex min-h-16 flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 -outline-offset-2 hover:bg-muted sm:px-4.5"
							>
								<span class="w-24 shrink-0"><StatusBadge status="warning" /></span>
								<span class="min-w-0 flex-[1_1_18rem]">
									<span class="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
										<span class="font-mono text-[0.84375rem] font-semibold break-all">
											{c.name}
										</span>
										<span class="text-[0.8125rem] wrap-anywhere text-muted-foreground">
											{L.container(c.project)}
										</span>
									</span>
									<span class="block text-status-pending">
										{#if nearLimit(c) && c.limitBytes}
											{L.nearLimit(
												formatBytes(c.usedBytes),
												Math.round(pct(c.usedBytes, c.limitBytes)),
												formatBytes(c.limitBytes)
											)}
										{:else if c.growth}
											{L.growing(formatBytes(c.growth.bytesPerDay))}
										{/if}
									</span>
								</span>
								<span class="flex-[0_1_14rem] text-[0.8125rem] text-muted-foreground">
									{#if c.growth}{L.growingSince(length(c.growth.since))}{/if}
								</span>
								<span class="flex items-center gap-1 text-[0.8125rem] whitespace-nowrap text-link">
									{L.seeContainer}<ArrowRight class="size-3.5" aria-hidden="true" />
								</span>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
			{#if monitors.inMaintenance}
				<a
					href={resolve('/maintenance')}
					class="flex min-h-11 items-center gap-2 border-t px-4 py-3 text-sm -outline-offset-2 hover:bg-muted sm:px-4.5"
				>
					<Wrench class="size-4 text-status-maintenance" aria-hidden="true" />
					{t.maintenance.quiet(monitors.inMaintenance)}
				</a>
			{/if}
		</section>
	{/if}

	{#if !noMonitors}
		<h2 class="mt-2 text-sm font-semibold text-muted-foreground">{L.groups.status}</h2>
		<div
			class="grid grid-cols-2 gap-3 max-sm:*:last:col-span-2 sm:max-xl:grid-cols-6 sm:max-xl:*:col-span-2 sm:max-xl:*:nth-[n+4]:col-span-3 xl:grid-cols-5"
		>
			<StatTile
				label={T.health}
				value={health === null ? '–' : `${health}%`}
				sub={!monitors.loaded
					? undefined
					: unknownCount
						? T.unknown(unknownCount)
						: active
							? T.healthOf(up, active)
							: failingPlanned
								? t.live.maintenance(monitors.inMaintenance)
								: T.allPaused}
				href={resolve('/monitors')}
				icon={HeartPulse}
				tone={downCount ? 'down' : pendingCount ? 'pending' : health === 100 ? 'up' : undefined}
			/>
			<StatTile
				label={L.monitors}
				value={monitors.loaded ? monitors.items.length : '–'}
				sub={monitors.loaded ? T.paused(pausedCount) : undefined}
				href={resolve('/monitors')}
				icon={Activity}
			/>
			<StatTile
				label={t.status.up}
				value={monitors.loaded ? up : '–'}
				href="{resolve('/monitors')}?status=up"
				icon={CircleCheck}
				tone="up"
			/>
			<StatTile
				label={L.warn}
				value={monitors.loaded ? pendingCount + heavy.length : '–'}
				sub={monitors.loaded ? warnText : undefined}
				href={pendingCount || !heavy.length
					? `${resolve('/monitors')}?status=pending`
					: resolve('/memory')}
				icon={TriangleAlert}
				tone="pending"
				strong={pendingCount + heavy.length > 0}
			/>
			<StatTile
				label={t.status.down}
				value={monitors.loaded ? downCount : '–'}
				sub={monitors.loaded ? downText : undefined}
				tail={monitors.loaded ? downTail : undefined}
				href="{resolve('/monitors')}?status=down"
				icon={CircleX}
				tone="down"
				strong={downCount > 0}
			/>
		</div>
	{/if}

	{#if pins.total}
		<section aria-labelledby="pinned" class="panel p-4 sm:p-4.5">
			<div class="mb-3 flex items-center justify-between gap-3">
				<h2 id="pinned" class="flex items-center gap-1.5 font-semibold">
					<Pin class="size-4 text-muted-foreground" aria-hidden="true" />{t.monitor.pinned}
				</h2>
				{#if pins.total > pins.shown.length}
					<a
						href={resolve('/monitors?pinned=1')}
						class="text-[0.8125rem] text-link hover:underline"
					>
						{t.monitor.allPinned(pins.total)}
					</a>
				{/if}
			</div>
			<ul class="grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-4">
				{#each pins.shown as m (m.id)}
					<li class="min-w-0">
						<a
							href={monitorUrl(m.id)}
							class="grid h-full content-start gap-1.5 rounded-md border px-3 py-2.5 hover:bg-muted"
						>
							<span class="truncate text-sm font-medium" title={m.name}>{m.name}</span>
							<span class="flex flex-wrap items-center gap-x-2.5 gap-y-1">
								<StatusBadge status={shownStatus(m)} />
								{#if m.maintenance?.active && m.status !== 'maintenance'}
									<StatusBadge status="maintenance" />
								{/if}
								<span class="text-[0.8125rem] text-muted-foreground tabular-nums">
									{[
										m.lastResponseMs !== null && t.monitor.ms(m.lastResponseMs),
										m.uptime24h !== null && `${m.uptime24h}% ${t.dashboard.in24h}`
									]
										.filter(Boolean)
										.join(' · ') || t.monitor.noData}
								</span>
							</span>
						</a>
					</li>
				{/each}
			</ul>
		</section>
	{/if}

	{#snippet line(
		values: (number | null)[],
		what: string,
		scaleOf: (range: { min: number; max: number }) => { min: number; max: number },
		text: (n: number) => string
	)}
		{const all = $derived(sparkRange(values))}
		{const full = $derived(sparkRange(splitPartial(values, partial).full))}
		{#if all}
			<div title={M.partial}>
				<Sparkline {values} {partial} scale={scaleOf(all)} label={M.line(what, per)} />
				{#if full}
					<p class="mt-1 text-xs text-muted-foreground tabular-nums">
						{M.range(per, text(full.min), text(full.max))}
					</p>
				{/if}
			</div>
		{/if}
	{/snippet}
	<section aria-labelledby="range" aria-busy={switching}>
		<!-- Stacked on the narrowest phones, where only some of the headings fit beside it. -->
		<div
			class="mb-3 flex items-center justify-between gap-x-3 gap-y-2 max-[22rem]:flex-col max-[22rem]:items-start"
		>
			<h2 id="range" class="text-sm font-semibold text-muted-foreground">
				{t.incidents.ranges[shown]}
			</h2>
			<RangePicker {ranges} bind:value={() => range, setRange} />
		</div>
		<!-- The delay keeps a quick answer from flashing. -->
		<div
			class="grid grid-cols-1 gap-3 transition-opacity md:grid-cols-2 min-[110rem]:grid-cols-4 {switching
				? 'opacity-50 delay-150'
				: ''}"
		>
			<MetricCard
				title={M.titled(M.response, span)}
				value={overview?.current.avgResponseMs ?? '–'}
				unit={overview?.current.avgResponseMs == null ? undefined : 'ms'}
				sub={overview?.current.avgResponseMs == null ? noResponse : sinceText(M.httpAverage)}
				delta={responseDelta}
				loading={overviewLoading}
				message={overviewMessage}
			>
				{@render line(response, M.response, responseScale, t.monitor.ms)}
			</MetricCard>

			<MetricCard
				title={M.titled(M.uptime, span)}
				value={overview?.current.uptime ?? '–'}
				unit={overview?.current.uptime == null ? undefined : '%'}
				sub={overview?.current.uptime == null ? noUptime : sinceText(M.allAverage)}
				delta={uptimeDelta}
				loading={overviewLoading}
				message={overviewMessage}
			>
				{@render line(uptime, M.uptime, uptimeScale, (n) => `${n}%`)}
			</MetricCard>

			<MetricCard
				title={M.titled(M.slowest, span)}
				value={overview?.slowest?.avgResponseMs ?? '–'}
				unit={overview?.slowest ? 'ms' : undefined}
				name={overview?.slowest?.name}
				sub={overview?.slowest ? M.httpOnly : noResponse}
				href={overview?.slowest ? monitorUrl(overview.slowest.id) : undefined}
				loading={overviewLoading}
				message={overviewMessage}
			/>

			<MetricCard
				title={M.titled(O.title, span)}
				value={outages?.count}
				unit={O.times}
				sub={noMonitors
					? t.home.empty
					: outages?.longestSeconds == null
						? sinceText(O.none)
						: O.sub(outages.monitors, t.incidents.duration(durationParts(outages.longestSeconds)))}
				delta={outageDelta}
				loading={overviewLoading}
				message={overviewMessage}
			>
				<div class="flex h-9 items-end gap-0.5" role="img" aria-label={O.chart(per)}>
					{#each outageBars as bar, i (i)}
						<div class="flex h-full flex-1 items-end" title={bar.title}>
							{#if !bar.empty}
								<div
									class="w-full {bar.height
										? 'rounded-t-xs bg-status-down'
										: 'h-0.5 bg-muted'} {bar.partial ? 'opacity-60' : ''}"
									style={bar.height ? `height: ${bar.height}%` : ''}
								></div>
							{/if}
						</div>
					{/each}
				</div>
				<div class="mt-1 flex justify-between text-xs text-muted-foreground" aria-hidden="true">
					<span>{O.start(span)}</span><span>{L.now}</span>
				</div>
				<p class="mt-1.5 flex flex-wrap justify-between gap-x-3 text-[0.8125rem]">
					<a href="{resolve('/incidents')}?range={shown}" class="text-link hover:underline">
						{O.see}
					</a>
					{#if outages?.ongoing}
						<span class="inline-flex items-center gap-1 font-medium text-status-down">
							<CircleX class="size-3.5" aria-hidden="true" />{O.ongoing(outages.ongoing)}
						</span>
					{/if}
				</p>
			</MetricCard>
		</div>
		<!-- Always in the page, so that a screen reader announces the text when it appears. -->
		<div class="flex flex-wrap items-center gap-3 {overviewError ? 'mt-2' : ''}">
			<p role="status" class="text-sm text-muted-foreground">{overviewError}</p>
			{#if overviewError}
				<Button variant="outline" size="sm" onclick={loadOverview}>{t.containers.retry}</Button>
			{/if}
		</div>
	</section>

	<h2 class="mt-2 text-sm font-semibold text-muted-foreground">{L.groups.rest}</h2>

	{#if monitors.loaded && monitors.items.length}
		<section aria-labelledby="health" class="flex flex-wrap gap-x-7 gap-y-4 panel p-4 sm:p-4.5">
			<div class="grid min-w-0 flex-[3_1_26rem] content-start gap-3">
				<h2 id="health" class="font-semibold">
					{L.health.title}
					<span class="text-[0.8125rem] font-normal text-muted-foreground">
						{L.health.count(monitors.items.length, dockerContainers?.length ?? null)}
					</span>
				</h2>
				<div>
					<h3
						class="mb-1.5 text-xs leading-5 text-subtle-foreground in-[:lang(en)]:font-mono in-[:lang(en)]:tracking-wider in-[:lang(en)]:uppercase"
					>
						{L.health.monitors}
					</h3>
					<StatusGrid cells={monitorCells} />
				</div>
				{#if containerCells?.length || (!docker && containers.length)}
					<div>
						<h3
							class="mb-1.5 text-xs leading-5 text-subtle-foreground in-[:lang(en)]:font-mono in-[:lang(en)]:tracking-wider in-[:lang(en)]:uppercase"
						>
							{L.health.containers}
						</h3>
						{#if containerCells}
							<StatusGrid cells={containerCells} />
						{:else}
							<div class="flex flex-wrap gap-1.5">
								{#each containers as c (c.name)}<Skeleton class="size-11 sm:size-7" />{/each}
							</div>
						{/if}
					</div>
				{/if}
				<ul class="flex flex-wrap gap-x-4 gap-y-1 text-[0.8125rem] text-muted-foreground">
					{#each legend as l (l.word)}
						<li class="inline-flex items-center gap-1">
							<l.icon class="size-3.5 {l.cls}" aria-hidden="true" />{l.word}
							<span class="tabular-nums">{l.n}</span>
						</li>
					{/each}
				</ul>
			</div>
			<dl
				aria-label={L.health.byType}
				class="grid min-w-40 flex-[1_1_10rem] content-start gap-1 text-[0.8125rem]"
			>
				{#each typeCounts as c (c.type)}
					<div class="flex justify-between gap-2">
						<dt class="text-muted-foreground">{t.typeShort[c.type]}</dt>
						<dd class="font-semibold tabular-nums">{c.n}</dd>
					</div>
				{/each}
				{#if dockerContainers || !docker}
					<div class="flex justify-between gap-2">
						<dt class="text-muted-foreground">{L.health.containers}</dt>
						<dd class="font-semibold tabular-nums">{dockerContainers?.length ?? '–'}</dd>
					</div>
				{/if}
			</dl>
		</section>
	{/if}

	<ProjectCards
		list={docker}
		stale={dockerStale}
		memory={containers}
		{heavy}
		totalBytes={host?.totalBytes}
		onretry={retryDocker}
	/>

	<div class="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
		<section class="panel p-4 sm:p-4.5">
			<h2 class="mb-2 font-semibold">{L.events}</h2>
			{#if events.length}
				<ul class="text-sm">
					{#each events as c (c.key)}
						{const look = $derived(statusLook[c.status])}
						<li class="border-t first:border-t-0">
							<a
								href={monitorUrl(c.monitorId)}
								class="flex items-start gap-2.5 py-2.5 hover:bg-muted"
							>
								<look.icon class="mt-0.5 size-4 shrink-0 {look.cls}" aria-hidden="true" />
								<div class="min-w-0 flex-1">
									<span class="block truncate font-medium" title={c.monitorName}>
										{c.monitorName}
									</span>
									<!-- Two lines on a phone, where a title cannot be opened. -->
									<div class="max-sm:line-clamp-2 max-sm:wrap-anywhere sm:truncate">
										<span class="mr-1 font-medium {look.cls}">{t.status[c.status]}</span>
										{#if c.message}
											<span class="text-muted-foreground" title={causeText(c.message)}>
												{causeText(c.message)}
											</span>
										{/if}
									</div>
								</div>
								{#if c.ago}
									<time
										datetime={c.time}
										title={fullTime.format(new Date(c.time))}
										class="shrink-0 text-[0.8125rem] leading-5 whitespace-nowrap text-muted-foreground tabular-nums"
									>
										{t.ago[c.ago.unit](c.ago.n)}
									</time>
								{/if}
							</a>
						</li>
					{/each}
				</ul>
			{:else}
				<p class="text-sm text-muted-foreground">
					{recent ? L.noEvents : changesFailed ? t.detail.loadFailed : t.home.loading}
				</p>
				{#if !recent && changesFailed}
					<Button variant="outline" size="sm" class="mt-3" onclick={loadChanges}>
						{t.containers.retry}
					</Button>
				{/if}
			{/if}
		</section>

		<div class="grid grid-cols-1 content-start gap-4">
			<MetricCard
				title={t.memory.host}
				value={hostPct}
				unit="%"
				sub={host ? L.ramOf(formatBytes(host.usedBytes), formatBytes(host.totalBytes)) : undefined}
				href={resolve('/memory')}
				delta={ram?.delta == null
					? null
					: {
							n: ram.delta,
							text: L.delta.points(ram.delta),
							basis: L.delta.basis(t.detail.ranges['24h']),
							label: L.delta.vsBefore(t.detail.ranges['24h'])
						}}
				message={host
					? undefined
					: !memory
						? t.memory.loadFailed
						: memory.sampledAt
							? t.memory.noHost
							: t.memory.waiting}
			>
				{#if ram && ram.values.length > 1}<Sparkline values={ram.values} />{/if}
			</MetricCard>

			<section class="panel p-4 sm:p-4.5">
				<div class="mb-2 flex items-center justify-between gap-3">
					<h2 class="font-semibold">{L.ram.title}</h2>
					<a href={resolve('/memory')} class="text-[0.8125rem] text-link hover:underline">
						{L.seeAll}
					</a>
				</div>
				{#if containers.length && ramParts.length}
					<RamBar parts={ramParts} />
					{#if ramNote}<p class="mb-2 text-xs text-muted-foreground">{ramNote}</p>{/if}
					<ul class="text-sm">
						{#each ramParts as p (p.color)}
							<li>
								<a
									href={p.kind === 'container'
										? resolve('/containers/[name]', { name: p.name })
										: resolve('/memory')}
									class="flex items-center gap-2 py-1.5 hover:bg-muted"
								>
									<span class="size-2 shrink-0 rounded-full {p.color}" aria-hidden="true"></span>
									<span
										class="min-w-0 flex-1 truncate {p.kind === 'container'
											? 'font-mono text-[0.8125rem]'
											: 'text-muted-foreground'}"
										title={p.label}
									>
										{p.label}
									</span>
									<span class="tabular-nums">{p.size}</span>
									{#if p.percent}
										<span class="w-10 text-right text-muted-foreground tabular-nums">
											{p.percent}
										</span>
									{/if}
								</a>
							</li>
						{/each}
					</ul>
				{:else}
					<p class="text-sm text-muted-foreground">
						{!memory
							? t.memory.loadFailed
							: memory.docker === 'off'
								? t.memory.dockerOff
								: memory.docker === 'error'
									? t.memory.dockerError
									: t.memory.nothing}
					</p>
					{#if !memory}
						<Button
							variant="outline"
							size="sm"
							class="mt-3"
							onclick={() => invalidate('app:memory')}
						>
							{t.containers.retry}
						</Button>
					{/if}
				{/if}
			</section>
		</div>
	</div>
</main>
