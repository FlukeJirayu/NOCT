<script lang="ts">
	import uPlot from 'uplot';
	import 'uplot/dist/uPlot.min.css';
	import type { components } from '#lib/api/schema.js';
	import { lonePoints, pointAt, withGaps } from '#lib/chart-gaps.js';
	import { chartTooltip, reachOf } from '#lib/chart-tooltip.js';
	import { formatBytes } from '#lib/memory.js';
	import { locale, t } from '#lib/strings.js';
	import { theme } from '#lib/theme.svelte.js';

	type Series = {
		name: string;
		color: string; // CSS variable
		points: components['schemas']['MemoryPoint'][];
	};
	// step is the time between points, in ms.
	type Props = { series: Series[]; from: number; to: number; step: number };
	let { series, from, to, step }: Props = $props();

	let box = $state<HTMLDivElement>();
	let width = $state(0);
	const HEIGHT = 260;
	const DAY = 86_400_000;
	const hm = new Intl.DateTimeFormat(locale, {
		hour: '2-digit',
		minute: '2-digit',
		hour12: false
	});
	const dm = new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'short' });
	const full = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' });
	const empty = $derived(series.every((s) => s.points.length === 0));

	// The canvas does not inherit the page font.
	const AXIS_FONT = '12px "Inter Variable", "Noto Sans Thai", sans-serif';

	function css(name: string) {
		return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
	}

	const tooltip = chartTooltip({
		time: (_idx, ms) => full.format(ms),
		value: formatBytes,
		noData: t.detail.noValue,
		lines: () => series
	});

	// One shared time axis. A time without a point stays empty, and so does a hole in the
	// data (Noct was off), so the line breaks there instead of crossing it.
	function table() {
		const maps = series.map(
			(s) => new Map(s.points.map((p) => [Date.parse(p.time), p.usedBytes] as const))
		);
		const times = [...new Set(maps.flatMap((m) => [...m.keys()]))].sort((a, b) => a - b);
		const { xs, src } = withGaps(times, () => step);
		const axis = { xs: xs.map((x) => x / 1000), src };
		const lines = maps.map((m) => src.map((i) => (i === null ? null : (m.get(times[i]) ?? null))));
		return { axis, lines };
	}

	// Rebuilt when data or size changes, as in response-chart.
	$effect(() => {
		if (!box || width === 0) return;
		void theme.dark; // colours are read from CSS below: redraw when the theme changes
		const fg = css('--muted-foreground');
		const line = css('--border');
		const grid = { stroke: line, width: 1, dash: [4, 4] };
		const { axis, lines } = table();
		const plot = new uPlot(
			{
				width,
				height: HEIGHT,
				legend: { show: true }, // hover readout
				cursor: {
					points: { size: 8 },
					dataIdx: (u, _series, nearest, x) => pointAt(axis, nearest, x, reachOf(u))
				},
				plugins: [tooltip],
				scales: {
					x: { time: true, min: from / 1000, max: to / 1000 },
					y: { range: (_u, _min, max) => [0, Math.max(1 << 20, max * 1.15)] }
				},
				axes: [
					{
						stroke: fg,
						font: AXIS_FONT,
						grid,
						ticks: { stroke: line },
						// Dates only: one label a day at most.
						...(to - from > 2 * DAY ? { incrs: [1, 2, 5, 10].map((d) => (d * DAY) / 1000) } : {}),
						values: (_u, splits) =>
							splits.map((v) => (to - from <= 2 * DAY ? hm : dm).format(v * 1000))
					},
					{
						stroke: fg,
						font: AXIS_FONT,
						grid,
						ticks: { stroke: line },
						size: 72,
						incrs: Array.from({ length: 36 }, (_, i) => 2 ** (i + 10)),
						values: (_u, splits) => splits.map(formatBytes)
					}
				],
				series: [
					{ label: t.detail.time, value: (_u, v) => (v == null ? '–' : full.format(v * 1000)) },
					...series.map((s, i) => ({
						label: s.name,
						stroke: css(s.color),
						// Fills of several lines mix their colours and look like a stacked chart.
						fill:
							series.length === 1
								? `color-mix(in srgb, ${css(s.color)} 10%, transparent)`
								: undefined,
						width: 2,
						spanGaps: false,
						points: { show: false, filter: () => lonePoints(lines[i]), fill: css(s.color) },
						value: (_u: uPlot, v: number | null) => (v == null ? '–' : formatBytes(v))
					}))
				]
			},
			[axis.xs, ...lines],
			box
		);
		return () => plot.destroy();
	});
</script>

<div bind:clientWidth={width} class="w-full">
	{#if empty}
		<p class="grid place-items-center text-sm text-muted-foreground" style="height: {HEIGHT}px">
			{t.memory.noPoints}
		</p>
	{:else}
		<!-- One legend entry a line on phones, so a longer value does not move the page. Long
		     container names wrap. -->
		<div
			bind:this={box}
			class="[&_.u-legend]:wrap-anywhere max-sm:[&_.u-legend_:is(th,td,.u-label)]:inline! max-sm:[&_.u-legend_tr]:block!"
			role="img"
			aria-label={t.memory.chartLabel(series.map((s) => s.name).join(', '))}
		></div>
	{/if}
</div>
