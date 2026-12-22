<script lang="ts">
	import { untrack } from 'svelte';
	import MemoryChart from '#lib/components/memory-chart.svelte';
	import RangePicker from '#lib/components/range-picker.svelte';
	import { memoryHistory, type MemoryRange } from '#lib/memory.js';
	import { t } from '#lib/strings.js';

	// The host without names. A new version (any value) reloads the chart.
	type Props = { title: string; names?: string[]; version: unknown };
	let { title, names = [], version }: Props = $props();

	const MAX = 4; // chart colours
	const ranges: MemoryRange[] = ['24h', '7d', '30d'];
	let range = $state<MemoryRange>('24h');
	let history = $state<Awaited<ReturnType<typeof memoryHistory>>>(null);
	let failed = $state(false);
	let request = 0;

	$effect(() => {
		void version;
		const [r, shown] = [range, names.slice(0, MAX)];
		void untrack(async () => {
			const mine = ++request;
			const h = await memoryHistory(r, shown);
			if (mine !== request) return; // a newer choice won
			failed = !h;
			if (h) history = h;
		});
	});
</script>

<section class="border-b px-4 py-5 sm:px-6">
	<div class="mb-4 flex flex-wrap items-center justify-between gap-2">
		<h2 class="font-medium">{title}</h2>
		<RangePicker {ranges} bind:value={range} />
	</div>
	{#if names.length > MAX}
		<p class="mb-3 text-sm text-muted-foreground">{t.memory.firstOnly(MAX, names.length)}</p>
	{/if}
	{#if failed}<p role="alert" class="text-sm text-destructive">{t.detail.loadFailed}</p>{/if}
	{#if history}
		<MemoryChart
			from={history.from}
			to={history.to}
			step={history.step}
			series={history.series.map((s, i) => ({
				name: s.name || t.memory.used,
				color: s.name ? `--chart-${i + 1}` : '--primary',
				points: s.points
			}))}
		/>
	{/if}
</section>
