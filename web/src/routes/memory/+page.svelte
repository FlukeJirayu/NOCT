<script lang="ts">
	import { untrack } from 'svelte';
	import { invalidate } from '$app/navigation';
	import { resolve } from '$app/paths';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Gauge from '@lucide/svelte/icons/gauge';
	import TrendingUp from '@lucide/svelte/icons/trending-up';
	import X from '@lucide/svelte/icons/x';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import MemoryChart from '#lib/components/memory-chart.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { groupByProject } from '#lib/containers.js';
	import { formatBytes, nearLimit, type ContainerMemory } from '#lib/memory.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Point = components['schemas']['MemoryPoint'];
	type Range = '1h' | '24h' | '7d' | '30d';

	let { data }: PageProps = $props();
	const L = t.memory;
	const MINUTE = 60_000;
	const HOUR = 60 * MINUTE;
	const ranges: Record<Range, { ms: number; res: 'raw' | '10m' | '1h'; step: number }> = {
		'1h': { ms: HOUR, res: 'raw', step: MINUTE },
		'24h': { ms: 24 * HOUR, res: '10m', step: 10 * MINUTE },
		'7d': { ms: 7 * 24 * HOUR, res: '10m', step: 10 * MINUTE },
		'30d': { ms: 30 * 24 * HOUR, res: '1h', step: HOUR }
	};
	const clock = new Intl.DateTimeFormat('th-TH', { timeStyle: 'short' });
	const date = new Intl.DateTimeFormat('th-TH', { day: 'numeric', month: 'short' });

	const memory = $derived(data.memory);
	const host = $derived(memory?.host ?? null);
	const containers = $derived(memory?.containers ?? []);
	const total = $derived(containers.reduce((n, c) => n + c.usedBytes, 0));
	const growing = $derived(containers.filter((c) => c.growth));
	const near = $derived(containers.filter(nearLimit));
	const groups = $derived(
		groupByProject(containers)
			.map((g) => ({ ...g, used: g.items.reduce((n, c) => n + c.usedBytes, 0) }))
			.sort((a, b) => b.used - a.used)
	);

	const VIEW_KEY = 'noct.memory.view';
	let grouped = $state(localStorage.getItem(VIEW_KEY) === 'grouped');
	function setGrouped(on: boolean) {
		grouped = on;
		localStorage.setItem(VIEW_KEY, on ? 'grouped' : 'separate');
	}
	const opened = $state<Record<string, boolean>>({});

	// Containers in the chart. Each keeps its slot, and so its colour, while others come and go.
	const slots = $state<(string | null)[]>([null, null, null, null]);
	const picked = $derived(slots.filter((n) => n !== null));
	const colorOf = (name: string) => `--chart-${slots.indexOf(name) + 1}`;
	function toggle(name: string) {
		const at = slots.indexOf(name);
		const free = slots.indexOf(null);
		if (at >= 0) slots[at] = null;
		else if (free >= 0) slots[free] = name;
	}

	let range = $state<Range>('24h');
	let chart = $state<{
		series: { name: string; color: string; points: Point[] }[];
		from: number;
		to: number;
		step: number;
	}>({ series: [], from: 0, to: 0, step: MINUTE });
	let failed = $state(false);
	let request = 0;

	async function loadHistory(r: Range, names: string[]) {
		const mine = ++request;
		const to = Date.now();
		const from = to - ranges[r].ms;
		const { data: d } = await api
			.GET('/memory/history', {
				params: {
					query: {
						from: new Date(from).toISOString(),
						resolution: ranges[r].res,
						...(names.length ? { name: names } : {})
					}
				}
			})
			.catch(() => ({ data: undefined }));
		if (mine !== request) return; // a newer choice won
		failed = !d;
		if (!d) return;
		chart = {
			series: d.series.map((s) => ({
				name: s.name || L.used,
				color: s.name ? colorOf(s.name) : '--primary',
				points: s.points
			})),
			from,
			to,
			step: ranges[r].step
		};
	}

	// Reloads for a new range or choice, and after each new reading.
	$effect(() => {
		void memory?.sampledAt;
		const [r, names] = [range, picked];
		untrack(() => void loadHistory(r, names));
	});

	$effect(() => {
		const timer = setInterval(() => {
			if (!document.hidden) void invalidate('app:memory');
		}, MINUTE);
		return () => clearInterval(timer);
	});

	const pct = (n: number, of: number) => (of > 0 ? (n / of) * 100 : 0);
</script>

{#snippet legend(color: string, label: string, value: string)}
	<div class="flex items-center gap-2 text-sm">
		<span class="size-2 shrink-0 rounded-full {color}" aria-hidden="true"></span>
		<dt class="text-muted-foreground">{label}</dt>
		<dd class="ml-auto tabular-nums">{value}</dd>
	</div>
{/snippet}

{#snippet bar(parts: { color: string; share: number }[])}
	<div class="my-4 flex h-2 gap-0.5" aria-hidden="true">
		{#each parts as p (p.color)}
			<div class="rounded-xs {p.color}" style="width: {p.share}%"></div>
		{/each}
	</div>
{/snippet}

{#snippet row(c: ContainerMemory, max: number)}
	{const slot = $derived(slots.indexOf(c.name))}
	<li>
		<button
			type="button"
			aria-pressed={slot >= 0}
			disabled={slot < 0 && picked.length === slots.length}
			onclick={() => toggle(c.name)}
			class="grid w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 px-4 py-2.5 text-left -outline-offset-2 enabled:hover:bg-muted/50 disabled:cursor-not-allowed aria-pressed:bg-muted sm:px-6"
		>
			<span class="flex min-w-0 items-center gap-2">
				<span
					class="size-2.5 shrink-0 rounded-full border border-muted-foreground"
					style={slot >= 0 ? `background: var(${colorOf(c.name)}); border-color: transparent` : ''}
					aria-hidden="true"
				></span>
				<span class="truncate text-sm">{c.name}</span>
				{#if c.growth}<TrendingUp
						class="size-4 shrink-0 text-status-pending"
						aria-label={L.growing}
					/>{/if}
				{#if nearLimit(c)}<Gauge
						class="size-4 shrink-0 text-status-down"
						aria-label={L.nearLimit}
					/>{/if}
			</span>
			<span class="text-sm tabular-nums">{formatBytes(c.usedBytes)}</span>
			<span class="col-span-2 h-1 rounded-xs bg-muted" aria-hidden="true">
				<span class="block h-full rounded-xs bg-primary/70" style="width: {pct(c.usedBytes, max)}%"
				></span>
			</span>
		</button>
	</li>
{/snippet}

<svelte:head><title>{L.title} · {t.appName}</title></svelte:head>

<main>
	<PageHeader title={L.title}>
		{#if memory}
			<p class="text-sm text-muted-foreground">
				{memory.sampledAt ? L.sampledAt(clock.format(new Date(memory.sampledAt))) : L.waiting}
			</p>
		{/if}
	</PageHeader>

	{#if !memory}
		<div class="grid justify-items-center gap-3 px-4 py-16 text-center">
			<p role="alert" class="text-destructive">{L.loadFailed}</p>
			<Button variant="outline" onclick={() => invalidate('app:memory')}>
				{t.containers.retry}
			</Button>
		</div>
	{:else}
		{#if memory.docker !== 'ok'}
			<p role="status" class="border-b px-4 py-3 text-sm text-status-pending sm:px-6">
				{memory.docker === 'off' ? L.dockerOff : L.dockerError}
			</p>
		{/if}

		<div class="grid grid-cols-1 border-b max-lg:divide-y lg:grid-cols-3 lg:divide-x">
			<section class="px-4 py-5 sm:px-6">
				<h2 class="text-sm text-muted-foreground">{L.host}</h2>
				{#if host}
					<p class="mt-1 text-3xl tabular-nums">
						{formatBytes(host.usedBytes)}
						<span class="text-base text-muted-foreground">
							{L.of(formatBytes(host.totalBytes))}
						</span>
					</p>
					{@render bar([
						{ color: 'bg-primary', share: pct(host.usedBytes, host.totalBytes) },
						{ color: 'bg-primary/35', share: pct(host.cacheBytes, host.totalBytes) },
						{ color: 'bg-foreground/15', share: pct(host.freeBytes, host.totalBytes) }
					])}
					<dl class="grid gap-1.5">
						{@render legend('bg-primary', L.used, formatBytes(host.usedBytes))}
						{@render legend('bg-primary/35', L.cache, formatBytes(host.cacheBytes))}
						{@render legend('bg-foreground/15', L.free, formatBytes(host.freeBytes))}
					</dl>
					{#if host.swapTotalBytes > 0}
						<p class="mt-3 text-xs text-muted-foreground tabular-nums">
							{L.swap(formatBytes(host.swapUsedBytes), formatBytes(host.swapTotalBytes))}
						</p>
					{/if}
				{:else}
					<p class="mt-2 text-sm">{memory.sampledAt ? L.noHost : L.waiting}</p>
				{/if}
			</section>

			<section class="px-4 py-5 sm:px-6">
				<h2 class="text-sm text-muted-foreground">{L.containers}</h2>
				<p class="mt-1 text-3xl tabular-nums">
					{formatBytes(total)}
					<span class="text-base text-muted-foreground">{L.running(containers.length)}</span>
				</p>
				{#if host}
					{const other = $derived(Math.max(0, host.usedBytes - total))}
					{@render bar([
						{ color: 'bg-primary', share: pct(total, total + other) },
						{ color: 'bg-foreground/30', share: pct(other, total + other) }
					])}
					<dl class="grid gap-1.5">
						{@render legend('bg-primary', t.nav.containers, formatBytes(total))}
						{@render legend('bg-foreground/30', L.other, formatBytes(other))}
					</dl>
				{/if}
			</section>

			<section class="px-4 py-5 sm:px-6">
				<h2 class="text-sm text-muted-foreground">{L.check}</h2>
				<p class="mt-1 text-3xl tabular-nums">
					{growing.length + near.length}
					<span class="text-base text-muted-foreground">{L.checkUnit}</span>
				</p>
				{#if growing.length + near.length === 0}
					<p class="mt-4 text-sm">{L.noWarnings}</p>
				{:else}
					<ul class="mt-4 grid gap-2 text-sm">
						{#each growing as c (c.name)}
							<li class="flex items-start gap-2">
								<TrendingUp class="mt-0.5 size-4 shrink-0 text-status-pending" aria-hidden="true" />
								<div class="min-w-0">
									<a
										href={resolve('/containers/[name]', { name: c.name })}
										class="block truncate font-medium hover:underline"
									>
										{c.name}
									</a>
									{#if c.growth}
										<p class="text-muted-foreground">
											{L.growing}
											{L.perDay(formatBytes(c.growth.bytesPerDay))} · {L.growth(
												formatBytes(c.growth.bytes),
												date.format(new Date(c.growth.since))
											)}
										</p>
									{/if}
								</div>
							</li>
						{/each}
						{#each near as c (c.name)}
							<li class="flex items-start gap-2">
								<Gauge class="mt-0.5 size-4 shrink-0 text-status-down" aria-hidden="true" />
								<div class="min-w-0">
									<a
										href={resolve('/containers/[name]', { name: c.name })}
										class="block truncate font-medium hover:underline"
									>
										{c.name}
									</a>
									{#if c.limitBytes}
										<p class="text-muted-foreground">
											{L.nearLimit} · {L.limit(
												Math.round(pct(c.usedBytes, c.limitBytes)),
												formatBytes(c.limitBytes)
											)}
										</p>
									{/if}
								</div>
							</li>
						{/each}
					</ul>
				{/if}
				<p class="mt-4 text-xs text-muted-foreground">{L.growthHint}</p>
			</section>
		</div>

		<section class="border-b px-4 py-5 sm:px-6">
			<div class="mb-4 flex flex-wrap items-center justify-between gap-2">
				<h2 class="font-medium">{picked.length ? L.chartCompare : L.chartHost}</h2>
				<div
					role="radiogroup"
					aria-label={t.detail.rangeLabel}
					class="flex gap-1 rounded-md border p-0.5"
				>
					{#each Object.keys(ranges) as Range[] as r (r)}
						<Button
							size="sm"
							variant={range === r ? 'secondary' : 'ghost'}
							role="radio"
							aria-checked={range === r}
							onclick={() => (range = r)}
						>
							{t.detail.ranges[r]}
						</Button>
					{/each}
				</div>
			</div>
			{#if picked.length}
				<div class="mb-3 flex flex-wrap items-center gap-2">
					{#each picked as name (name)}
						<Button
							variant="outline"
							size="xs"
							class="max-w-full"
							aria-label={L.remove(name)}
							onclick={() => toggle(name)}
						>
							<span
								class="size-2 shrink-0 rounded-full"
								style="background: var({colorOf(name)})"
								aria-hidden="true"
							></span>
							<span class="truncate">{name}</span><X aria-hidden="true" />
						</Button>
					{/each}
					<Button variant="ghost" size="xs" onclick={() => slots.fill(null)}>{L.showHost}</Button>
				</div>
			{:else if containers.length}
				<p class="mb-3 text-sm text-muted-foreground">{L.chartHint(slots.length)}</p>
			{/if}
			{#if failed}<p role="alert" class="text-sm text-destructive">
					{t.detail.loadFailed}
				</p>{/if}
			<MemoryChart {...chart} />
		</section>

		<section class="border-b">
			<div class="flex flex-wrap items-center justify-between gap-2 px-4 pt-5 pb-3 sm:px-6">
				<h2 class="font-medium">{L.ranking}</h2>
				<div class="flex gap-1" role="group" aria-label={t.containers.view}>
					<Button
						size="sm"
						variant={grouped ? 'secondary' : 'ghost'}
						aria-pressed={grouped}
						onclick={() => setGrouped(true)}
					>
						{t.containers.grouped}
					</Button>
					<Button
						size="sm"
						variant={grouped ? 'ghost' : 'secondary'}
						aria-pressed={!grouped}
						onclick={() => setGrouped(false)}
					>
						{t.containers.separate}
					</Button>
				</div>
			</div>
			{#if containers.length === 0}
				<p class="px-4 py-10 text-center text-sm text-muted-foreground">{L.nothing}</p>
			{:else if grouped}
				<ul class="divide-y border-t">
					{#each groups as g (g.project)}
						<li>
							<button
								type="button"
								aria-expanded={!!opened[g.project]}
								onclick={() => (opened[g.project] = !opened[g.project])}
								class="grid w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 px-4 py-2.5 text-left -outline-offset-2 hover:bg-muted/50 sm:px-6"
							>
								<span class="flex min-w-0 items-center gap-2">
									<ChevronRight
										class="size-4 shrink-0 transition-transform {opened[g.project]
											? 'rotate-90'
											: ''}"
										aria-hidden="true"
									/>
									<span class="truncate text-sm font-medium">
										{g.project || t.containers.noProject}
									</span>
									<span class="shrink-0 text-xs text-muted-foreground">
										{L.members(g.items.length)}
									</span>
								</span>
								<span class="text-sm tabular-nums">{formatBytes(g.used)}</span>
								<span class="col-span-2 h-1 rounded-xs bg-muted" aria-hidden="true">
									<span
										class="block h-full rounded-xs bg-primary/70"
										style="width: {pct(g.used, groups[0].used)}%"
									></span>
								</span>
							</button>
							{#if opened[g.project]}
								<ul class="divide-y border-t bg-muted/30 sm:pl-6">
									{#each g.items as c (c.name)}{@render row(c, groups[0].used)}{/each}
								</ul>
							{/if}
						</li>
					{/each}
				</ul>
			{:else}
				<ul class="grid border-t xl:grid-cols-2">
					{#each containers as c (c.name)}{@render row(c, containers[0].usedBytes)}{/each}
				</ul>
			{/if}
		</section>
	{/if}
</main>
