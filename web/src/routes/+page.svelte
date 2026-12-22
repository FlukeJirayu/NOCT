<script lang="ts">
	import { untrack } from 'svelte';
	import { invalidate } from '$app/navigation';
	import { resolve } from '$app/paths';
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import Gauge from '@lucide/svelte/icons/gauge';
	import Plus from '@lucide/svelte/icons/plus';
	import TrendingUp from '@lucide/svelte/icons/trending-up';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import MemoryChart from '#lib/components/memory-chart.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import RangePicker from '#lib/components/range-picker.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { formatBytes, memoryHistory, nearLimit, type MemoryRange } from '#lib/memory.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Status = components['schemas']['MonitorStatus'];
	type Change = components['schemas']['RecentChange'];

	let { data }: PageProps = $props();
	const L = t.overview;
	const MINUTE = 60_000;
	const HOUR = 60 * MINUTE;
	const MAX_OUTAGES = 1000; // the API's page limit
	const clock = new Intl.DateTimeFormat('th-TH', { timeStyle: 'short' });
	const dayClock = new Intl.DateTimeFormat('th-TH', {
		day: 'numeric',
		month: 'short',
		hour: '2-digit',
		minute: '2-digit'
	});

	$effect(() => monitors.use());

	const order: Status[] = ['up', 'down', 'pending', 'maintenance', 'paused'];
	const counts = $derived(
		order
			.map((status) => ({
				status,
				n: monitors.items.filter((m) => m.status === status).length
			}))
			.filter((c) => c.n > 0)
	);
	const up = $derived(counts.find((c) => c.status === 'up')?.n ?? 0);
	const troubled = $derived(
		monitors.items
			.filter((m) => m.status === 'down' || m.status === 'pending')
			.toSorted((a, b) => a.status.localeCompare(b.status) || a.name.localeCompare(b.name, 'th'))
	);

	let recent = $state<Change[] | null>(null);
	let outages = $state<Change[]>([]);
	let end = $state(Date.now()); // of the 24 hours in the chart
	let changesFailed = $state(false);
	let changesRequest = 0;

	async function loadChanges() {
		const mine = ++changesRequest;
		const now = Date.now();
		const since = new Date(now - 24 * HOUR).toISOString();
		const [latest, down] = await Promise.all([
			api.GET('/changes', { params: { query: { limit: 8 } } }),
			api.GET('/changes', { params: { query: { since, status: 'down', limit: MAX_OUTAGES } } })
		]).catch(() => [{ data: undefined }, { data: undefined }]);
		if (mine !== changesRequest) return;
		changesFailed = !latest.data || !down.data;
		if (!latest.data || !down.data) return;
		recent = latest.data.items;
		outages = down.data.items;
		end = now;
	}

	// Again whenever a monitor changes status, and each minute so old outages drop out.
	const statuses = $derived(monitors.items.map((m) => `${m.id}:${m.status}`).join());
	$effect(() => {
		void statuses;
		void loadChanges();
	});
	$effect(() => {
		const timer = setInterval(() => {
			if (document.hidden) return;
			void invalidate('app:memory');
			void loadChanges();
		}, MINUTE);
		return () => clearInterval(timer);
	});

	const hours = $derived.by(() => {
		const bins = Array.from({ length: 24 }, () => 0);
		for (const o of outages) {
			const ago = Math.floor((end - Date.parse(o.time)) / HOUR);
			bins[23 - Math.min(23, Math.max(0, ago))]++;
		}
		return bins;
	});
	const busiest = $derived(Math.max(4, ...hours)); // one outage alone is a short bar
	const worst = $derived(
		Object.values(Object.groupBy(outages, (o) => o.monitorId))
			.map((list) => ({ id: list![0].monitorId, name: list![0].monitorName, n: list!.length }))
			.sort((a, b) => b.n - a.n)
			.slice(0, 3)
	);

	const memory = $derived(data.memory);
	const host = $derived(memory?.host ?? null);
	const containers = $derived(memory?.containers ?? []);
	const heavy = $derived(containers.filter((c) => c.growth || nearLimit(c)));

	const ranges: MemoryRange[] = ['24h', '7d', '30d'];
	let range = $state<MemoryRange>('24h');
	let history = $state<Awaited<ReturnType<typeof memoryHistory>>>(null);
	let historyFailed = $state(false);
	let historyRequest = 0;
	$effect(() => {
		void memory?.sampledAt;
		const r = range;
		void untrack(async () => {
			const mine = ++historyRequest;
			const h = await memoryHistory(r);
			if (mine !== historyRequest) return;
			historyFailed = !h;
			if (h) history = h;
		});
	});

	const pct = (n: number, of: number) => (of > 0 ? (n / of) * 100 : 0);
	const monitorUrl = (id: number) => resolve('/monitors/[id]', { id: String(id) });
</script>

<svelte:head><title>{L.title} · {t.appName}</title></svelte:head>

<main>
	<PageHeader title={L.title}>
		{#if monitors.loaded}
			<p role="status" class="flex items-center gap-2 text-sm text-muted-foreground">
				{#if monitors.connected}
					<span class="size-2 rounded-full bg-status-up" aria-hidden="true"></span>{L.live}
				{:else}{t.home.reconnecting}{/if}
			</p>
		{/if}
	</PageHeader>

	<div class="grid grid-cols-1 border-b max-lg:divide-y lg:grid-cols-3 lg:divide-x">
		<section class="px-4 py-5 sm:px-6">
			<h2 class="text-sm text-muted-foreground">{L.monitors}</h2>
			{#if !monitors.loaded}
				<p class="mt-2 text-sm text-muted-foreground">{t.home.loading}</p>
			{:else if monitors.items.length === 0}
				<p class="mt-2 mb-4 text-sm">{L.none}</p>
				<Button href={resolve('/monitors/new')}><Plus />{t.dashboard.addFirst}</Button>
			{:else}
				<a href={resolve('/monitors')} class="mt-1 block text-3xl tabular-nums hover:underline">
					{up}
					<span class="text-base text-muted-foreground">{L.upOf(monitors.items.length)}</span>
				</a>
				<div class="my-4 flex h-2 gap-0.5" aria-hidden="true">
					{#each counts as c (c.status)}
						<div
							class="min-w-1 rounded-xs"
							style="flex: {c.n} 1 0; background: var(--status-{c.status})"
						></div>
					{/each}
				</div>
				<ul class="grid gap-1.5">
					{#each counts as c (c.status)}
						<li>
							<a
								href="{resolve('/monitors')}?status={c.status}"
								class="flex items-center justify-between text-sm hover:underline"
							>
								<StatusBadge status={c.status} /><span class="tabular-nums">{c.n}</span>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
		</section>

		<section class="px-4 py-5 sm:px-6">
			<h2 class="text-sm text-muted-foreground">{L.outages}</h2>
			{#if recent === null}
				<p class="mt-2 text-sm text-muted-foreground">
					{changesFailed ? t.detail.loadFailed : t.home.loading}
				</p>
			{:else}
				<p class="mt-1 text-3xl tabular-nums">
					{outages.length === MAX_OUTAGES ? L.atLeast(MAX_OUTAGES) : outages.length}
					<span class="text-base text-muted-foreground">{L.times}</span>
				</p>
				<div
					role="img"
					aria-label={L.hourly(outages.length)}
					class="mt-4 flex h-12 items-end gap-0.5"
				>
					{#each hours as n, i (i)}
						<div
							class="flex h-full flex-1 items-end"
							title={L.hour(
								clock.format(end - (24 - i) * HOUR),
								clock.format(end - (23 - i) * HOUR),
								n
							)}
						>
							<div
								class="w-full {n ? 'rounded-t-xs bg-status-down' : 'h-0.5 bg-muted'}"
								style={n ? `height: ${Math.max(12, pct(n, busiest))}%` : ''}
							></div>
						</div>
					{/each}
				</div>
				<div
					class="mt-1 mb-3 flex justify-between text-xs text-muted-foreground"
					aria-hidden="true"
				>
					<span>{L.ago24h}</span><span>{L.now}</span>
				</div>
				{#if worst.length}
					<ul class="grid gap-1.5 text-sm">
						{#each worst as w (w.id)}
							<li>
								<a href={monitorUrl(w.id)} class="flex justify-between gap-3 hover:underline">
									<span class="truncate">{w.name}</span>
									<span class="shrink-0 tabular-nums">{w.n} {L.times}</span>
								</a>
							</li>
						{/each}
					</ul>
				{:else}
					<p class="text-sm">{L.noOutages}</p>
				{/if}
			{/if}
		</section>

		<section class="px-4 py-5 sm:px-6">
			<h2 class="text-sm text-muted-foreground">{t.memory.host}</h2>
			{#if host}
				<a href={resolve('/memory')} class="mt-1 block text-3xl tabular-nums hover:underline">
					{formatBytes(host.usedBytes)}
					<span class="text-base text-muted-foreground">
						{t.memory.of(formatBytes(host.totalBytes))}
					</span>
				</a>
				<div class="my-4 h-2 rounded-xs bg-muted" aria-hidden="true">
					<div
						class="h-full rounded-xs bg-primary"
						style="width: {pct(host.usedBytes, host.totalBytes)}%"
					></div>
				</div>
				<dl class="grid gap-1.5 text-sm">
					<div class="flex justify-between">
						<dt class="text-muted-foreground">{t.memory.cache}</dt>
						<dd class="tabular-nums">{formatBytes(host.cacheBytes)}</dd>
					</div>
					<div class="flex justify-between">
						<dt class="text-muted-foreground">{t.memory.free}</dt>
						<dd class="tabular-nums">{formatBytes(host.freeBytes)}</dd>
					</div>
				</dl>
			{:else}
				<p class="mt-2 text-sm">
					{!memory ? t.memory.loadFailed : memory.sampledAt ? t.memory.noHost : t.memory.waiting}
				</p>
			{/if}
		</section>
	</div>

	{#if host}
		<section class="border-b px-4 py-5 sm:px-6">
			<div class="mb-4 flex flex-wrap items-center justify-between gap-2">
				<h2 class="font-medium">{t.memory.chartHost}</h2>
				<RangePicker {ranges} bind:value={range} />
			</div>
			{#if historyFailed}
				<p role="alert" class="text-sm text-destructive">{t.detail.loadFailed}</p>
			{/if}
			{#if history}
				<MemoryChart
					from={history.from}
					to={history.to}
					step={history.step}
					series={history.series.map((s) => ({
						name: t.memory.used,
						color: '--primary',
						points: s.points
					}))}
				/>
			{/if}
		</section>
	{/if}

	<div class="grid grid-cols-1 border-b max-lg:divide-y lg:grid-cols-3 lg:divide-x">
		<section class="px-4 py-5 sm:px-6">
			<h2 class="mb-3 font-medium">{L.attention}</h2>
			{#if !monitors.loaded}
				<p class="text-sm text-muted-foreground">{t.home.loading}</p>
			{:else if troubled.length + heavy.length === 0}
				<p class="flex items-center gap-2 text-sm">
					<CircleCheck class="size-4 text-status-up" aria-hidden="true" />{L.allGood}
				</p>
			{:else}
				<ul class="grid gap-2.5 text-sm">
					{#each troubled as m (m.id)}
						<li>
							<a href={monitorUrl(m.id)} class="flex justify-between gap-3 hover:underline">
								<span class="truncate">{m.name}</span>
								<span class="shrink-0"><StatusBadge status={m.status} /></span>
							</a>
						</li>
					{/each}
					{#each heavy as c (c.name)}
						<li>
							<a href={resolve('/memory')} class="flex justify-between gap-3 hover:underline">
								<span class="truncate">{c.name}</span>
								<span class="inline-flex shrink-0 items-center gap-1 font-medium">
									{#if nearLimit(c)}
										<Gauge class="size-4 text-status-down" aria-hidden="true" />{t.memory.nearLimit}
									{:else}
										<TrendingUp class="size-4 text-status-pending" aria-hidden="true" />{t.memory
											.growing}
									{/if}
								</span>
							</a>
						</li>
					{/each}
				</ul>
			{/if}
		</section>

		<section class="px-4 py-5 sm:px-6">
			<h2 class="mb-3 font-medium">{L.events}</h2>
			{#if recent?.length}
				<ul class="grid gap-2.5 text-sm">
					{#each recent as c (`${c.monitorId} ${c.time}`)}
						<li>
							<a
								href={monitorUrl(c.monitorId)}
								class="grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 hover:underline"
								title={c.message}
							>
								<span class="truncate">{c.monitorName}</span>
								<StatusBadge status={c.status} />
								<time datetime={c.time} class="text-xs text-muted-foreground tabular-nums">
									{dayClock.format(new Date(c.time))}
								</time>
							</a>
						</li>
					{/each}
				</ul>
			{:else}
				<p class="text-sm text-muted-foreground">
					{recent ? L.noEvents : changesFailed ? t.detail.loadFailed : t.home.loading}
				</p>
			{/if}
		</section>

		<section class="px-4 py-5 sm:px-6">
			<div class="mb-3 flex items-center justify-between gap-3">
				<h2 class="font-medium">{L.top}</h2>
				<a href={resolve('/memory')} class="text-sm text-muted-foreground hover:underline">
					{L.seeAll}
				</a>
			</div>
			{#if containers.length}
				<ul class="grid gap-3 text-sm">
					{#each containers.slice(0, 6) as c (c.name)}
						<li class="grid gap-1">
							<a
								href={resolve('/containers/[name]', { name: c.name })}
								class="flex justify-between gap-3 hover:underline"
							>
								<span class="truncate">{c.name}</span>
								<span class="shrink-0 tabular-nums">{formatBytes(c.usedBytes)}</span>
							</a>
							<div class="h-1 rounded-xs bg-muted" aria-hidden="true">
								<div
									class="h-full rounded-xs bg-primary/70"
									style="width: {pct(c.usedBytes, containers[0].usedBytes)}%"
								></div>
							</div>
						</li>
					{/each}
				</ul>
			{:else}
				<p class="text-sm text-muted-foreground">
					{memory?.docker === 'off' ? t.memory.dockerOff : t.memory.nothing}
				</p>
			{/if}
		</section>
	</div>
</main>
