<script lang="ts">
	import uPlot from 'uplot';
	import 'uplot/dist/uPlot.min.css';
	import type { components } from '#lib/api/schema.js';
	import { locale, t } from '#lib/strings.js';
	import { theme } from '#lib/theme.svelte.js';

	type Point = components['schemas']['HeartbeatPoint'];
	let { points, from, to }: { points: Point[]; from: number; to: number } = $props();

	let box = $state<HTMLDivElement>();
	let width = $state(0);
	const HEIGHT = 220;
	const DAY = 86_400_000;
	const hm = new Intl.DateTimeFormat(locale, {
		hour: '2-digit',
		minute: '2-digit',
		hour12: false
	});
	const dm = new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'short' });

	const downCount = $derived(points.filter((p) => p.status === 'down').length);

	// The canvas does not inherit the page font.
	const AXIS_FONT = '12px "Inter Variable", "Noto Sans Thai", sans-serif';

	function css(name: string) {
		return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
	}

	// Rebuilt when data or size changes; uPlot is cheap to create and this keeps it simple.
	$effect(() => {
		if (!box || width === 0) return;
		void theme.dark; // colours are read from CSS below: redraw when the theme changes
		const xs = points.map((p) => Date.parse(p.time) / 1000);
		const ys = points.map((p) => p.responseMs ?? null);
		const down = points.map((p) => p.status === 'down' || p.status === 'pending');
		const fg = css('--muted-foreground');
		const grid = css('--border');
		const plot = new uPlot(
			{
				width,
				height: HEIGHT,
				legend: { show: true }, // hover readout of time and ms
				cursor: { points: { size: 6 } },
				scales: {
					x: { time: true, min: from / 1000, max: to / 1000 },
					y: { range: (_u, _min, max) => [0, Math.max(10, max * 1.15)] }
				},
				axes: [
					{
						stroke: fg,
						font: AXIS_FONT,
						grid: { stroke: grid, width: 1, dash: [4, 4] },
						ticks: { stroke: grid },
						// 24h clock for short ranges, day and month for long ones.
						values: (_u, splits) =>
							splits.map((v) => (to - from <= 2 * DAY ? hm : dm).format(v * 1000))
					},
					{
						stroke: fg,
						font: AXIS_FONT,
						grid: { stroke: grid, width: 1, dash: [4, 4] },
						ticks: { stroke: grid },
						size: 48
					}
				],
				series: [
					{ label: t.detail.time },
					{
						label: 'ms',
						stroke: css('--chart-1'), // not a status colour: the line is not a verdict
						width: 1.5,
						spanGaps: false,
						points: { show: false }
					}
				],
				hooks: {
					// Shade failed points behind the line, so a gap reads as an outage.
					drawClear: [
						(u) => {
							const ctx = u.ctx;
							ctx.save();
							ctx.fillStyle = css('--status-down');
							ctx.globalAlpha = 0.25;
							const step = xs.length > 1 ? (xs[xs.length - 1] - xs[0]) / (xs.length - 1) : 60;
							for (let i = 0; i < xs.length; i++) {
								if (!down[i]) continue;
								const x0 = u.valToPos(xs[i], 'x', true);
								const x1 = u.valToPos(xs[i] + step, 'x', true);
								ctx.fillRect(x0, u.bbox.top, Math.max(2, x1 - x0), u.bbox.height);
							}
							ctx.restore();
						}
					]
				}
			},
			[xs, ys],
			box
		);
		return () => plot.destroy();
	});
</script>

<div bind:clientWidth={width} class="w-full">
	{#if points.length === 0}
		<p class="grid place-items-center text-sm text-muted-foreground" style="height: {HEIGHT}px">
			{t.detail.noPoints}
		</p>
	{:else}
		<div
			bind:this={box}
			role="img"
			aria-label={t.detail.chartLabel(points.length, downCount)}
		></div>
	{/if}
</div>
