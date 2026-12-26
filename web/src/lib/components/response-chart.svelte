<script lang="ts">
	import uPlot from 'uplot';
	import 'uplot/dist/uPlot.min.css';
	import type { components } from '#lib/api/schema.js';
	import { checkSpacing, failedBand, lonePoints, pointAt, withGaps } from '#lib/chart-gaps.js';
	import { chartTooltip, reachOf } from '#lib/chart-tooltip.js';
	import { locale, t } from '#lib/strings.js';
	import { theme } from '#lib/theme.svelte.js';

	type Point = components['schemas']['HeartbeatPoint'];
	// step is the normal time between points. A point is one check, or with a bucket all the
	// checks in that much time. All in ms.
	type Props = { points: Point[]; from: number; to: number; step: number; bucket: number };
	let { points, from, to, step, bucket }: Props = $props();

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
	const full = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' });

	const downCount = $derived(points.filter((p) => p.status === 'down').length);

	// The canvas does not inherit the page font.
	const AXIS_FONT = '12px "Inter Variable", "Noto Sans Thai", sans-serif';

	function css(name: string) {
		return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
	}

	const number = new Intl.NumberFormat(locale);

	// What the tooltip says about the check or the checks at a point, besides the time.
	function note(p: Point): string | null {
		if (p.downCount === undefined)
			return p.status === 'pending'
				? t.detail.retrying
				: p.status === 'up'
					? null
					: p.status === 'unknown'
						? t.bar.unknown
						: t.status[p.status];
		const [failed, paused, unknown] = [p.downCount, p.maintenanceCount ?? 0, p.unknownCount ?? 0];
		const all = (p.upCount ?? 0) + failed + paused + unknown;
		if (failed) return t.detail.checksFailed(failed, all);
		if (paused) return t.detail.checksMaintenance(paused, all);
		return unknown ? t.detail.checksUnknown(unknown, all) : null;
	}

	let at: (Point | null)[] = []; // the point of each time on the axis
	const tooltip = chartTooltip({
		time: (i, ms) =>
			i !== null && bucket
				? full.formatRange(ms, Math.max(ms, Math.min(ms + bucket, to)))
				: full.format(ms),
		value: t.monitor.ms,
		noData: t.detail.noValue,
		lines: () => [{ name: t.detail.response, color: '--chart-1' }],
		status: (i) => {
			const p = at[i];
			return p && note(p);
		}
	});

	// Rebuilt when data or size changes; uPlot is cheap to create and this keeps it simple.
	$effect(() => {
		if (!box || width === 0) return;
		void theme.dark; // colours are read from CSS below: redraw when the theme changes
		const times = points.map((p) => Date.parse(p.time) / 1000);
		const axis = withGaps(times, checkSpacing(times, step / 1000));
		const { xs } = axis;
		at = axis.src.map((i) => (i === null ? null : points[i]));
		const ys = at.map((p) => p?.responseMs ?? null);
		const failed = at.map((p) => p?.status === 'down' || p?.status === 'pending');
		const band = (u: uPlot, i: number) =>
			failedBand(xs, i, step / 1000, to / 1000, u.posToVal(2, 'x') - u.posToVal(0, 'x'));
		const fg = css('--muted-foreground');
		const grid = css('--border');
		const plot = new uPlot(
			{
				width,
				height: HEIGHT,
				legend: { show: true }, // hover readout of time and ms
				cursor: {
					points: { size: 6 },
					// Over a band read the failed point, and beside it never.
					dataIdx: (u, _series, nearest, x) => {
						const px = u.posToVal(1, 'x') - u.posToVal(0, 'x');
						const shaded = failed.findLastIndex((f, i) => {
							if (!f) return false;
							const [start, end] = band(u, i);
							return start < x + px && x < end;
						});
						if (shaded >= 0) return shaded;
						const i = failed[nearest] && xs[nearest] > x ? nearest - 1 : nearest;
						const read = i < 0 ? null : pointAt(axis, i, x, reachOf(u));
						return read !== null && failed[read] ? null : read;
					}
				},
				plugins: [tooltip],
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
						size: 56,
						values: (_u, splits) => splits.map((v) => number.format(v))
					}
				],
				series: [
					{ label: t.detail.time, value: (_u, v) => (v == null ? '–' : full.format(v * 1000)) },
					{
						label: 'ms',
						value: (_u, v) => (v == null ? '–' : number.format(v)),
						stroke: css('--chart-1'), // not a status colour: the line is not a verdict
						fill: `color-mix(in srgb, ${css('--chart-1')} 12%, transparent)`,
						width: 1.5,
						spanGaps: false,
						points: { show: false, filter: () => lonePoints(ys), fill: css('--chart-1') }
					}
				],
				hooks: {
					// Shade failed points behind the line, so a gap reads as an outage.
					drawClear: [
						(u) => {
							const ctx = u.ctx;
							ctx.save();
							ctx.beginPath();
							ctx.rect(u.bbox.left, u.bbox.top, u.bbox.width, u.bbox.height);
							ctx.clip();
							ctx.globalAlpha = 0.25;
							for (let i = 0; i < xs.length; i++) {
								if (!failed[i]) continue;
								const [x0, x1] = band(u, i).map((x) => u.valToPos(x, 'x', true));
								ctx.fillStyle = css(
									at[i]?.status === 'down' ? '--status-down' : '--status-pending'
								);
								ctx.fillRect(x0, u.bbox.top, x1 - x0, u.bbox.height);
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
		<!-- One legend entry a line on phones, so a longer value does not move the page. -->
		<div
			bind:this={box}
			class="max-sm:[&_.u-legend_tr]:block!"
			role="img"
			aria-label={t.detail.chartLabel(points.length, downCount)}
		></div>
	{/if}
</div>
