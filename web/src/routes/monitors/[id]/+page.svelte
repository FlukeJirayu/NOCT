<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import CircleStop from '@lucide/svelte/icons/circle-stop';
	import Pause from '@lucide/svelte/icons/pause';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Pin from '@lucide/svelte/icons/pin';
	import PinOff from '@lucide/svelte/icons/pin-off';
	import Play from '@lucide/svelte/icons/play';
	import Wrench from '@lucide/svelte/icons/wrench';
	import Trash from '@lucide/svelte/icons/trash-2';
	import { api } from '#lib/api/client.js';
	import { CERT_WARN_DAYS, certDaysLeft, certText } from '#lib/certs.js';
	import { CONTAINER_GONE, causeText, spanText } from '#lib/causes.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import DeleteMonitorDialog from '#lib/components/delete-monitor-dialog.svelte';
	import EndMaintenanceDialog from '#lib/components/end-maintenance-dialog.svelte';
	import HeartbeatBar from '#lib/components/heartbeat-bar.svelte';
	import MemoryHistory from '#lib/components/memory-history.svelte';
	import LogViewer from '#lib/components/log-viewer.svelte';
	import RangePicker from '#lib/components/range-picker.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import ResponseChart from '#lib/components/response-chart.svelte';
	import StartMaintenanceDialog from '#lib/components/start-maintenance-dialog.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { daysAgo, DOMAIN_WARN_DAYS, domainPhase } from '#lib/domains.js';
	import { untilText } from '#lib/maintenance.js';
	import { hideUserInfo } from '#lib/monitor-form.js';
	import { shownStatus } from '#lib/monitor-list.js';
	import { deleteMonitor, monitors, setPaused, setPinned } from '#lib/monitors.svelte.js';
	import { locale, t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Point = components['schemas']['HeartbeatPoint'];
	type Change = components['schemas']['StatusChange'];
	type Range = keyof typeof t.detail.ranges;

	let { data }: PageProps = $props();
	const L = t.detail;
	const HOUR = 3_600_000;
	// Resolution: raw up to 6h, 10m up to 7d, 1h beyond.
	const ranges: Record<Range, { ms: number; res: 'raw' | '10m' | '1h'; bucket: number }> = {
		'1h': { ms: HOUR, res: 'raw', bucket: 0 },
		'24h': { ms: 24 * HOUR, res: '10m', bucket: HOUR / 6 },
		'7d': { ms: 7 * 24 * HOUR, res: '10m', bucket: HOUR / 6 },
		'30d': { ms: 30 * 24 * HOUR, res: '1h', bucket: HOUR },
		'1y': { ms: 365 * 24 * HOUR, res: '1h', bucket: HOUR }
	};

	let range = $state<Range>('24h');
	let points = $state<Point[]>([]);
	let span = $state({ from: 0, to: 0, step: 0, bucket: 0 });
	let failed = $state(false);
	let changes = $state<Change[]>([]);
	let nextBefore = $state<string | null>(null);
	let changesFor = 0; // monitor id the list belongs to
	const id = $derived(data.monitor.id);

	// Live status and the last check come from the shared SSE store.
	const live = $derived(monitors.items.find((m) => m.id === id));
	const status = $derived(live?.status ?? data.monitor.status);
	const maintenance = $derived(live ? live.maintenance : data.monitor.maintenance);
	const pinned = $derived(live?.pinned ?? data.monitor.pinned);
	const unknown = $derived(!!live && shownStatus(live) === 'unknown');

	async function loadPoints(r: Range) {
		const to = Date.now();
		const from = to - ranges[r].ms;
		const { data: d } = await api.GET('/monitors/{monitorId}/heartbeats', {
			params: {
				path: { monitorId: id },
				query: { from: new Date(from).toISOString(), resolution: ranges[r].res, limit: 10000 }
			}
		});
		if (r !== range) return; // a newer choice won
		failed = !d;
		points = d?.items ?? [];
		// A monitor checked less often than the resolution has a point per check.
		const { intervalSeconds, retryIntervalSeconds } = data.monitor;
		const { bucket } = ranges[r];
		const step = Math.max(bucket, intervalSeconds * 1000, (retryIntervalSeconds ?? 0) * 1000);
		span = { from, to, step, bucket };
	}

	$effect(() => {
		void loadPoints(range);
	});

	// A new beat refreshes stats and changes at most once per 30s, and the chart only for
	// raw and 10m ranges: a 1h range would re-download thousands of points for one beat.
	let lastRefresh = Date.now();
	// A status change is refreshed at once: its reason and start time are in the changes.
	let loaded = false; // the page load already has the first status's changes
	$effect(() => {
		void status;
		if (loaded) untrack(() => void invalidate('app:monitor'));
		loaded = true;
	});
	$effect(() => {
		if (!live?.lastCheckedAt) return;
		untrack(() => {
			const now = Date.now();
			if (now - lastRefresh < 30_000) return;
			lastRefresh = now;
			if (ranges[range].res !== '1h') void loadPoints(range);
			void invalidate('app:monitor');
		});
	});

	// The first page comes from load; a refresh only prepends newer changes, so rows
	// loaded with "more" stay.
	$effect(() => {
		const first = data.changes;
		untrack(() => {
			if (changesFor !== id) {
				changesFor = id;
				changes = first.items;
				nextBefore = first.nextBefore;
				return;
			}
			const newest = changes[0] ? Date.parse(changes[0].time) : -Infinity;
			changes = [...first.items.filter((c) => Date.parse(c.time) > newest), ...changes];
		});
	});

	// The changes hold only the value from when the state began, and none from maintenance, so a
	// metric or disk monitor, or one that fails in maintenance, also reads its latest message. So
	// does a docker monitor: while Docker cannot be reached it keeps its status, and only that
	// message says so.
	const F = t.monitor.fields;
	const metric = $derived(data.monitor.metric);
	const disk = $derived(data.monitor.disk);
	const reads = $derived(!!(metric || disk) || status === 'maintenance');
	let latestBeat = $state<{ id: number; message: string | null } | null>(null);
	const readsLatest = $derived(reads || data.monitor.type === 'docker');
	const latest = $derived(readsLatest && latestBeat?.id === id ? latestBeat.message : null);
	const checkedAt = $derived(readsLatest ? live?.lastCheckedAt : null);
	$effect(() => {
		if (!checkedAt) return;
		let stale = false;
		const monitorId = id;
		void api
			.GET('/monitors/{monitorId}/heartbeats', {
				params: {
					path: { monitorId },
					query: { from: checkedAt, resolution: 'raw', limit: 10 }
				}
			})
			.then(
				({ data: d }) => d?.items.at(-1)?.message ?? null,
				() => null
			)
			.then((message) => {
				if (!stale) latestBeat = { id: monitorId, message };
			});
		return () => {
			stale = true;
		};
	});

	let loadingMore = false; // a second click must not append the same page twice
	async function more() {
		if (!nextBefore || loadingMore) return;
		loadingMore = true;
		const { data: d } = await api.GET('/monitors/{monitorId}/changes', {
			params: { path: { monitorId: id }, query: { before: nextBefore, limit: 50 } }
		});
		loadingMore = false;
		if (!d) return;
		changes = [...changes, ...d.items];
		nextBefore = d.nextBefore;
	}

	const fmt = new Intl.DateTimeFormat(locale, {
		day: 'numeric',
		month: 'short',
		hour: '2-digit',
		minute: '2-digit'
	});
	const clock = new Intl.DateTimeFormat(locale, { timeStyle: 'medium' });

	// The newest change says why and since when the monitor is in its current state.
	const current = $derived(changes[0]?.status === status ? changes[0] : null);
	const tone = $derived(
		status === 'down'
			? 'text-status-down'
			: status === 'pending'
				? 'text-status-pending'
				: 'text-muted-foreground'
	);
	// How long each state lasted: until the next newer change, or until now.
	const lasted = (i: number) =>
		spanText(changes[i].time, i === 0 ? Date.now() : Date.parse(changes[i - 1].time));

	const gone = $derived(
		data.monitor.type === 'docker' &&
			status === 'down' &&
			!unknown &&
			current?.message === CONTAINER_GONE
	);
	const editUrl = $derived(resolve('/monitors/[id]/edit', { id: String(id) }));
	let deleteOpen = $state(false);
	let startOpen = $state(false);
	let endOpen = $state(false);
	let actionError = $state('');

	async function toggle() {
		const ok = await setPaused(id, status !== 'paused');
		actionError = ok ? '' : t.monitor.updateFailed(data.monitor.name);
		if (ok) void invalidate('app:monitor');
	}
	async function togglePin() {
		const ok = await setPinned(id, !pinned);
		actionError = ok ? '' : t.monitor.pinFailed(data.monitor.name);
	}
	async function remove() {
		const ok = await deleteMonitor(id);
		if (ok) await goto(resolve('/monitors'));
		return ok;
	}
	const s = $derived(data.stats);
	const certDays = $derived(s?.certExpiresAt ? certDaysLeft(s.certExpiresAt, Date.now()) : null);
	const domain = $derived(data.monitor.domain);
	const phase = $derived(domain && domainPhase(domain));
	const day = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' });
	const uptimes = $derived([
		['24h', s?.uptime24h],
		['7d', s?.uptime7d],
		['30d', s?.uptime30d],
		['1y', s?.uptime1y]
	] as const);
</script>

<main class="page">
	<PageHeader
		title={data.monitor.name}
		subtitle="{t.typeShort[data.monitor.type]}{live?.target ? ` · ${live.target}` : ''}"
		back={{ href: resolve('/monitors'), label: L.back }}
	>
		<!-- One group, so that a narrow header moves them below the title together. -->
		<div class="flex flex-wrap items-center gap-2">
			<Button variant="outline" size="sm" onclick={toggle}>
				{#if status === 'paused'}<Play />{t.monitor.resume}{:else}<Pause />{t.monitor.pause}{/if}
			</Button>
			{#if maintenance?.active}
				<Button variant="outline" size="sm" onclick={() => (endOpen = true)}>
					<CircleStop />{t.maintenance.end.menu}
				</Button>
			{:else if status !== 'paused'}
				<Button variant="outline" size="sm" onclick={() => (startOpen = true)}>
					<Wrench />{t.maintenance.start.action}
				</Button>
			{/if}
			<Button variant="outline" size="sm" onclick={togglePin}>
				{#if pinned}<PinOff />{t.monitor.unpin}{:else}<Pin />{t.monitor.pin}{/if}
			</Button>
			<Button variant="outline" size="sm" href={editUrl}>
				<Pencil />{t.monitor.edit}
			</Button>
		</div>
	</PageHeader>

	{#if actionError}
		<p role="alert" class="panel px-4 py-3 text-sm break-words text-destructive">
			{actionError}
		</p>
	{/if}

	<!-- First: the state, why, and since when. -->
	<section
		class="flex flex-wrap items-start gap-x-10 gap-y-4 p-4 sm:p-4.5 {status === 'down' && !unknown
			? 'panel-down'
			: 'panel'}"
	>
		<div class="min-w-0 flex-[1_1_20rem]">
			<p class="flex flex-wrap gap-2 text-lg">
				<StatusBadge
					status={unknown ? 'unknown' : status}
					text={current && !unknown
						? t.dashboard.forSpan(t.status[status], spanText(current.time))
						: undefined}
				/>
				{#if maintenance?.active && status !== 'maintenance'}
					<StatusBadge status="maintenance" />
				{/if}
			</p>
			{#if status === 'maintenance'}
				<p class="mt-1 text-base wrap-anywhere">
					{latest ? t.maintenance.lastFailedWhy(causeText(latest)) : t.maintenance.lastFailed}
				</p>
			{/if}
			{#if maintenance}
				<p class="mt-1 text-sm wrap-anywhere text-muted-foreground">
					{#if maintenance.active}
						<a href={resolve('/maintenance')} class="text-link hover:underline">
							{maintenance.name}
						</a>
						· {t.maintenance.until(untilText(maintenance.until))}
					{:else}
						{t.maintenance.upcoming(maintenance.name, untilText(maintenance.startsAt))}
					{/if}
				</p>
			{/if}
			<!-- While a metric or disk is up, its message at the change is an old value: see the latest one. -->
			{#if current?.message && !unknown && !(reads && status === 'up')}<p
					class="mt-1 text-base break-words {tone}"
				>
					{causeText(current.message)}
				</p>{/if}
			{#if current && !unknown}
				<p class="mt-1 text-[0.8125rem] text-muted-foreground">
					{L.since(fmt.format(new Date(current.time)))}
				</p>
			{/if}
			{#if gone}
				<p class="mt-3 text-sm">{t.monitor.goneHint}</p>
				<div class="mt-3 flex flex-wrap gap-2">
					<Button variant="outline" size="sm" href={editUrl}>
						<Pencil />{t.monitor.pickContainer}
					</Button>
					<Button variant="outline" size="sm" onclick={() => (deleteOpen = true)}>
						<Trash />{t.monitor.deleteThis}
					</Button>
				</div>
			{/if}
		</div>
		<dl class="grid flex-[0_1_22rem] grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm">
			<dt class="text-muted-foreground">{L.lastCheck}</dt>
			<dd class="tabular-nums">
				{live?.lastCheckedAt ? clock.format(new Date(live.lastCheckedAt)) : L.never}
			</dd>
			<!-- The reason on the left is often the same text; an up metric or disk shows none there. -->
			{#if latest && status !== 'maintenance' && (unknown || (reads && status === 'up') || latest !== current?.message)}
				<dt class="text-muted-foreground">{L.latestMessage}</dt>
				<dd class="wrap-anywhere tabular-nums">{latest}</dd>
			{/if}
			{#if data.monitor.docker?.containers.length}
				<dt class="text-muted-foreground">{L.related}</dt>
				<dd class="flex flex-wrap gap-x-3 gap-y-1">
					{#each data.monitor.docker.containers as name (name)}
						<a
							href={resolve('/containers/[name]', { name })}
							class="font-mono text-[0.8125rem] break-all text-link hover:underline"
						>
							{name}
						</a>
					{/each}
				</dd>
			{/if}
		</dl>
	</section>

	<dl
		class="grid grid-cols-2 gap-3 {data.monitor.memory || disk
			? 'xl:grid-cols-4'
			: domain
				? 'sm:grid-cols-3 xl:grid-cols-4'
				: certDays === null
					? 'sm:grid-cols-3 xl:grid-cols-5'
					: 'sm:grid-cols-3 xl:grid-cols-6'}"
	>
		{#each uptimes as [r, v] (r)}
			<div class="panel px-4 py-3.5 max-sm:last:odd:col-span-2">
				<dt class="text-[0.8125rem] text-muted-foreground">{L.uptime(L.ranges[r])}</dt>
				{#if v == null}
					<dd class="mt-1 text-sm leading-8 text-muted-foreground">{t.monitor.noData}</dd>
				{:else}
					<dd class="mt-1 text-2xl font-semibold tabular-nums">{v}%</dd>
				{/if}
			</div>
		{/each}
		{#if !data.monitor.memory && !disk}
			<div class="panel px-4 py-3.5 max-sm:last:odd:col-span-2">
				<dt class="text-[0.8125rem] text-muted-foreground">{L.avgResponse}</dt>
				{#if s?.avgResponseMs24h == null}
					<dd class="mt-1 text-sm leading-8 text-muted-foreground">{t.monitor.noData}</dd>
				{:else}
					<dd class="mt-1 text-2xl font-semibold tabular-nums">
						{t.monitor.ms(s.avgResponseMs24h)}
					</dd>
				{/if}
			</div>
		{/if}
		{#if certDays !== null}
			<div class="panel px-4 py-3.5 max-sm:last:odd:col-span-2">
				<dt class="text-[0.8125rem] text-muted-foreground">{L.cert}</dt>
				<dd
					class="mt-1 text-2xl font-semibold tabular-nums {certDays <= CERT_WARN_DAYS
						? 'text-status-pending'
						: ''}"
				>
					{certText(certDays, L.expiry)}
				</dd>
			</div>
		{/if}
		{#if domain}
			<!-- Takes the rest of the row, whatever is beside it. -->
			<div
				class="panel px-4 py-3.5 {certDays === null
					? 'xl:col-span-3'
					: 'col-span-2 sm:col-span-3 xl:col-span-2'}"
			>
				<dt class="text-[0.8125rem] text-muted-foreground">{L.domain}</dt>
				{#if phase === 'missing'}
					<dd class="mt-1 font-semibold wrap-anywhere text-status-pending">{L.domainMissing}</dd>
				{:else if domain.daysLeft !== null && phase}
					<dd
						class="mt-1 text-2xl font-semibold tabular-nums {domain.daysLeft <= DOMAIN_WARN_DAYS
							? 'text-status-pending'
							: ''}"
					>
						{phase === 'left'
							? L.expiry.left(domain.daysLeft)
							: phase === 'expired'
								? L.expiry.expired(daysAgo(domain.daysLeft))
								: L.domainPassed}
					</dd>
				{/if}
				{#if domain.error}
					<dd class="mt-1 text-sm wrap-anywhere">{L.domainState.error} ({domain.error})</dd>
				{:else if phase === 'checking'}
					<dd class="mt-1 text-sm">{L.domainChecking}</dd>
				{:else if domain.state !== 'ok' && phase !== 'missing'}
					<dd class="mt-1 text-sm wrap-anywhere">{L.domainState[domain.state]}</dd>
				{/if}
				<dd class="mt-0.5 text-[0.8125rem] wrap-anywhere text-muted-foreground">
					{[
						domain.name,
						domain.expiresAt &&
							(phase === 'missing' ? L.domainLastDate : String)(
								day.format(new Date(domain.expiresAt))
							),
						domain.registrar
					]
						.filter(Boolean)
						.join(' · ')}
				</dd>
			</div>
		{/if}
	</dl>

	{#if live?.recent.length}
		<section class="panel p-4 sm:p-4.5">
			<div class="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
				<h2 class="font-semibold">{L.beats}</h2>
				<p class="text-[0.8125rem] text-muted-foreground">
					{live.recent.some((b) => b.status === 'unknown')
						? `${L.beatsLegend} · ${L.beatsUnknown}`
						: L.beatsLegend}
				</p>
			</div>
			<HeartbeatBar beats={live.recent} />
		</section>
	{/if}

	{#if data.monitor.memory}
		<MemoryHistory
			title={t.memory.history}
			names={data.monitor.memory.containers ?? []}
			version={live?.lastCheckedAt}
		/>
	{:else if !disk}
		<section class="panel p-4 sm:p-4.5">
			<div class="mb-4 flex flex-wrap items-center justify-between gap-2">
				<h2 class="font-semibold">{L.chartTitle}</h2>
				<RangePicker ranges={Object.keys(ranges) as Range[]} bind:value={range} />
			</div>
			{#if failed}<p role="alert" class="text-sm text-destructive">{L.loadFailed}</p>{/if}
			<ResponseChart {points} {...span} />
		</section>
	{/if}

	<section class="panel p-4 sm:p-4.5">
		<div class="mb-4 flex items-center justify-between gap-3">
			<h2 class="font-semibold">{L.events}</h2>
			<a
				href="{resolve('/incidents')}?monitorId={id}"
				class="text-[0.8125rem] text-link hover:underline"
			>
				{t.incidents.ofMonitor}
			</a>
		</div>
		{#if changes.length === 0}
			<p class="text-sm text-muted-foreground">{L.noEvents}</p>
		{:else}
			<table class="w-full text-sm">
				<thead class="text-left text-xs text-muted-foreground">
					<tr>
						<th class="py-2 pr-2 font-medium sm:pr-4">{L.time}</th><th
							class="py-2 pr-2 font-medium sm:pr-4"
						>
							{L.status}
						</th><th class="py-2 font-medium sm:pr-4">{L.lasted}</th><th
							class="py-2 font-medium max-sm:hidden"
						>
							{L.message}
						</th>
					</tr>
				</thead>
				<!-- One tbody per change: on a phone the message gets a row of its own, under its change. -->
				{#each changes as c, i (i)}
					<tbody class="border-t">
						<tr>
							<td class="py-2 pr-2 tabular-nums sm:pr-4 sm:whitespace-nowrap">
								{fmt.format(new Date(c.time))}
							</td>
							<td class="py-2 pr-2 whitespace-nowrap sm:pr-4">
								<StatusBadge status={c.status} />
								{#if c.previousStatus}<span class="block text-xs text-muted-foreground">
										{L.from(t.status[c.previousStatus])}
									</span>{/if}
							</td>
							<td class="py-2 whitespace-nowrap tabular-nums sm:pr-4">{lasted(i)}</td>
							<td class="py-2 wrap-anywhere text-muted-foreground max-sm:hidden">
								{c.message ?? ''}
							</td>
						</tr>
						{#if c.message}
							<tr class="sm:hidden">
								<td colspan="3" class="pb-2 wrap-anywhere text-muted-foreground">{c.message}</td>
							</tr>
						{/if}
					</tbody>
				{/each}
			</table>
			{#if nextBefore}
				<Button variant="outline" size="sm" class="mt-3" onclick={more}>{L.more}</Button>
			{/if}
		{/if}
	</section>

	<section class="panel p-4 sm:p-4.5">
		<div class="mb-3 flex items-center justify-between gap-3">
			<h2 class="font-semibold">{L.settings}</h2>
			<a href={editUrl} class="text-[0.8125rem] text-link hover:underline">
				{t.monitor.edit}
			</a>
		</div>
		<dl class="grid grid-cols-2 gap-x-6 gap-y-3 text-sm sm:grid-cols-3 xl:grid-cols-5">
			<div class="col-span-full">
				<dt class="text-[0.8125rem] text-muted-foreground">{t.monitor.sections.notify}</dt>
				{#if data.monitor.alerts === 'ok'}
					<dd>{L.channels(data.monitor.notificationIds.length)}</dd>
				{:else}
					<dd class="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1">
						<StatusBadge status="warning" text={t.monitor.alerts[data.monitor.alerts]} />
						{#if data.monitor.alerts === 'none'}
							<span>{L.noChannelBody}</span>
							<a href={editUrl} class="text-link hover:underline">{L.pickChannel}</a>
						{:else}
							<span>{L.channelFailingBody}</span>
							<a href={resolve('/notifications')} class="text-link hover:underline">
								{L.openNotifications}
							</a>
						{/if}
					</dd>
				{/if}
			</div>
			<div>
				<dt class="text-[0.8125rem] text-muted-foreground">{L.every}</dt>
				<dd>{L.seconds(data.monitor.intervalSeconds)}</dd>
			</div>
			<div>
				<dt class="text-[0.8125rem] text-muted-foreground">{L.timeout}</dt>
				<dd>{L.seconds(data.monitor.timeoutSeconds)}</dd>
			</div>
			<div>
				<dt class="text-[0.8125rem] text-muted-foreground">{L.retries}</dt>
				<dd>{L.times(data.monitor.retries)}</dd>
			</div>
			<div>
				<dt class="text-[0.8125rem] text-muted-foreground">{L.resend}</dt>
				<dd>{L.everyChecks(data.monitor.resendEveryChecks)}</dd>
			</div>
			{#if metric}
				<div class="col-span-full">
					<dt class="text-[0.8125rem] text-muted-foreground">{F.exporterUrl}</dt>
					<dd class="break-all">{hideUserInfo(metric.url)}</dd>
				</div>
				<div class="col-span-full">
					<dt class="text-[0.8125rem] text-muted-foreground">{F.metric}</dt>
					<dd class="font-mono text-[0.8125rem] break-all">{metric.metric}</dd>
				</div>
				{#if Object.keys(metric.labels).length}
					<div class="col-span-full">
						<dt class="text-[0.8125rem] text-muted-foreground">{L.labels}</dt>
						{#each Object.entries(metric.labels) as [k, v] (k)}
							<dd class="font-mono text-[0.8125rem] break-all">{k}={v}</dd>
						{/each}
					</div>
				{/if}
				<div>
					<dt class="text-[0.8125rem] text-muted-foreground">{F.op}</dt>
					<dd class="wrap-anywhere">{F.ops[metric.op]} {metric.threshold}</dd>
				</div>
				<div>
					<dt class="text-[0.8125rem] text-muted-foreground">{L.aggregate}</dt>
					<dd>{F.aggregates[metric.aggregate]}</dd>
				</div>
			{/if}
			{#if disk}
				<div class="col-span-full">
					<dt class="text-[0.8125rem] text-muted-foreground">{F.path}</dt>
					<dd class="font-mono text-[0.8125rem] break-all">{disk.path}</dd>
				</div>
				<div>
					<dt class="text-[0.8125rem] text-muted-foreground">{F.diskThreshold}</dt>
					<dd>{disk.threshold}</dd>
				</div>
			{/if}
			{#if data.monitor.tags.length}
				<div>
					<dt class="text-[0.8125rem] text-muted-foreground">{L.tags}</dt>
					<dd>{data.monitor.tags.join(', ')}</dd>
				</div>
			{/if}
		</dl>
	</section>

	{#if data.monitor.docker}
		<section class="panel p-4 sm:p-4.5">
			<h2 class="mb-4 font-semibold">{t.containers.logTitle}</h2>
			<div class="h-[36rem]">
				<LogViewer names={data.monitor.docker.containers} editHref={editUrl} />
			</div>
		</section>
	{/if}
</main>

<DeleteMonitorDialog name={data.monitor.name} bind:open={deleteOpen} ondelete={remove} />
<StartMaintenanceDialog bind:open={startOpen} targets={[{ id, name: data.monitor.name }]} />
{#if maintenance}
	<EndMaintenanceDialog
		bind:open={endOpen}
		windowId={maintenance.windowId}
		name={maintenance.name}
	/>
{/if}
