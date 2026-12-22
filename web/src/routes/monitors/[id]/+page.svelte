<script lang="ts">
	import { invalidate } from '$app/navigation';
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import Pencil from '@lucide/svelte/icons/pencil';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import LogViewer from '#lib/components/log-viewer.svelte';
	import ResponseChart from '#lib/components/response-chart.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Point = components['schemas']['HeartbeatPoint'];
	type Change = components['schemas']['StatusChange'];
	type Range = keyof typeof t.detail.ranges;

	let { data }: PageProps = $props();
	const L = t.detail;
	const HOUR = 3_600_000;
	// Resolution: raw up to 6h, 10m up to 7d, 1h beyond.
	const ranges: Record<Range, { ms: number; res: 'raw' | '10m' | '1h' }> = {
		'1h': { ms: HOUR, res: 'raw' },
		'24h': { ms: 24 * HOUR, res: '10m' },
		'7d': { ms: 7 * 24 * HOUR, res: '10m' },
		'30d': { ms: 30 * 24 * HOUR, res: '1h' },
		'1y': { ms: 365 * 24 * HOUR, res: '1h' }
	};

	let range = $state<Range>('24h');
	let points = $state<Point[]>([]);
	let span = $state({ from: 0, to: 0 });
	let failed = $state(false);
	let changes = $state<Change[]>([]);
	let nextBefore = $state<string | null>(null);
	let changesFor = 0; // monitor id the list belongs to
	const id = $derived(data.monitor.id);

	// Live status and the last check come from the shared SSE store.
	$effect(() => monitors.use());
	const live = $derived(monitors.items.find((m) => m.id === id));
	const status = $derived(live?.status ?? data.monitor.status);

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
		span = { from, to };
	}

	$effect(() => {
		void loadPoints(range);
	});

	// A new beat refreshes stats and changes at most once per 30s, and the chart only for
	// raw and 10m ranges: a 1h range would re-download thousands of points for one beat.
	let lastRefresh = Date.now();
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

	async function more() {
		if (!nextBefore) return;
		const { data: d } = await api.GET('/monitors/{monitorId}/changes', {
			params: { path: { monitorId: id }, query: { before: nextBefore, limit: 50 } }
		});
		if (!d) return;
		changes = [...changes, ...d.items];
		nextBefore = d.nextBefore;
	}

	const fmt = new Intl.DateTimeFormat('th-TH', { dateStyle: 'medium', timeStyle: 'medium' });
	const s = $derived(data.stats);
	const certDays = $derived(
		s?.certExpiresAt ? Math.floor((Date.parse(s.certExpiresAt) - Date.now()) / (24 * HOUR)) : null
	);
	const uptimes = $derived([
		['24h', s?.uptime24h],
		['7d', s?.uptime7d],
		['30d', s?.uptime30d],
		['1y', s?.uptime1y]
	] as const);
</script>

<svelte:head><title>{data.monitor.name} · {t.appName}</title></svelte:head>

<div class="mx-auto grid max-w-5xl grid-cols-1 gap-6 p-4 sm:p-6">
	<div class="flex flex-wrap items-start gap-3">
		<Button variant="ghost" size="icon-sm" href={resolve('/')} aria-label={L.back} title={L.back}>
			<ArrowLeft />
		</Button>
		<div class="min-w-0 flex-1">
			<h1 class="truncate text-2xl font-bold">{data.monitor.name}</h1>
			<p class="truncate text-sm text-muted-foreground">{live?.target ?? ''}</p>
		</div>
		<StatusBadge {status} />
		<Button variant="outline" size="sm" href={resolve('/monitors/[id]/edit', { id: String(id) })}>
			<Pencil />{t.monitor.edit}
		</Button>
	</div>

	<dl class="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
		{#each uptimes as [r, v] (r)}
			<div class="rounded-lg border p-3">
				<dt class="text-xs text-muted-foreground">{L.uptime(L.ranges[r])}</dt>
				<dd class="text-lg font-semibold tabular-nums">{v == null ? t.monitor.noData : `${v}%`}</dd>
			</div>
		{/each}
		<div class="rounded-lg border p-3">
			<dt class="text-xs text-muted-foreground">{L.avgResponse}</dt>
			<dd class="text-lg font-semibold tabular-nums">
				{s?.avgResponseMs24h == null ? t.monitor.noData : t.monitor.ms(s.avgResponseMs24h)}
			</dd>
		</div>
		{#if certDays !== null}
			<div class="rounded-lg border p-3">
				<dt class="text-xs text-muted-foreground">{L.cert}</dt>
				<dd class="text-lg font-semibold tabular-nums {certDays < 14 ? 'text-status-down' : ''}">
					{L.certDays(certDays)}
				</dd>
			</div>
		{/if}
	</dl>

	<Card.Root>
		<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-2">
			<Card.Title><h2>{L.chartTitle}</h2></Card.Title>
			<div role="radiogroup" aria-label={L.rangeLabel} class="flex gap-1 rounded-md border p-0.5">
				{#each Object.keys(ranges) as Range[] as r (r)}
					<Button
						size="sm"
						variant={range === r ? 'secondary' : 'ghost'}
						role="radio"
						aria-checked={range === r}
						onclick={() => (range = r)}
					>
						{L.ranges[r]}
					</Button>
				{/each}
			</div>
		</Card.Header>
		<Card.Content>
			{#if failed}<p role="alert" class="text-sm text-destructive">{L.loadFailed}</p>{/if}
			<ResponseChart {points} from={span.from} to={span.to} />
		</Card.Content>
	</Card.Root>

	<Card.Root>
		<Card.Header><Card.Title><h2>{L.events}</h2></Card.Title></Card.Header>
		<Card.Content>
			{#if changes.length === 0}
				<p class="text-sm text-muted-foreground">{L.noEvents}</p>
			{:else}
				<table class="w-full text-sm">
					<thead class="text-left text-xs text-muted-foreground">
						<tr>
							<th class="py-2 pr-4 font-medium">{L.time}</th><th class="py-2 pr-4 font-medium">
								{L.status}
							</th><th class="py-2 font-medium">{L.message}</th>
						</tr>
					</thead>
					<tbody class="divide-y">
						{#each changes as c, i (i)}
							<tr>
								<td class="py-2 pr-4 whitespace-nowrap tabular-nums">
									{fmt.format(new Date(c.time))}
								</td>
								<td class="py-2 pr-4 whitespace-nowrap">
									<StatusBadge status={c.status} />
									{#if c.previousStatus}<span class="block text-xs text-muted-foreground">
											{L.from(t.status[c.previousStatus])}
										</span>{/if}
								</td>
								<td class="py-2 break-all text-muted-foreground">{c.message ?? ''}</td>
							</tr>
						{/each}
					</tbody>
				</table>
				{#if nextBefore}
					<Button variant="outline" size="sm" class="mt-3" onclick={more}>{L.more}</Button>
				{/if}
			{/if}
		</Card.Content>
	</Card.Root>

	{#if data.monitor.docker}
		<Card.Root>
			<Card.Header><Card.Title><h2>{t.containers.logTitle}</h2></Card.Title></Card.Header>
			<Card.Content class="h-[36rem]">
				<LogViewer names={data.monitor.docker.containers} />
			</Card.Content>
		</Card.Root>
	{/if}
</div>
