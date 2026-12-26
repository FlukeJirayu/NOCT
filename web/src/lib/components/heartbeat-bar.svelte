<script lang="ts">
	import type { components } from '#lib/api/schema.js';
	import { locale, t } from '#lib/strings.js';

	type Beat = components['schemas']['MonitorSummary']['recent'][number];
	let { beats }: { beats: Beat[] } = $props();

	// One SVG per row instead of a div per bar.
	// Non-up bars are shorter and paused ones are outlines, so the bar reads without colour.
	const BAR = 6;
	const GAP = 2;
	const HEIGHT = 24;

	let width = $state(0);
	const count = $derived(Math.max(1, Math.floor((width + GAP) / (BAR + GAP))));
	const shown = $derived(beats.slice(-count));
	const offset = $derived(count - shown.length); // empty slots on the left

	const word = (s: Beat['status']) => (s === 'unknown' ? t.bar.unknown : t.status[s]);

	const counts = $derived(
		shown.reduce<Record<string, number>>(
			(acc, b) => ((acc[b.status] = (acc[b.status] ?? 0) + 1), acc),
			{}
		)
	);
	const label = $derived(
		shown.length === 0
			? t.bar.empty
			: t.bar.summary(
					shown.length,
					Object.entries(counts)
						.map(([s, n]) => `${word(s as Beat['status'])} ${n}`)
						.join(', ')
				)
	);
	const fmt = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' });
</script>

<div bind:clientWidth={width} class="w-full min-w-0">
	<svg width="100%" height={HEIGHT} role="img" aria-label={label} class="block">
		{#each { length: offset }, i (i)}
			<rect
				x={i * (BAR + GAP)}
				y={HEIGHT / 2 - 1}
				width={BAR}
				height="2"
				rx="1"
				class="fill-accent"
			/>
		{/each}
		{#each shown as b, i (i)}
			<rect
				x={(offset + i) * (BAR + GAP)}
				y={b.status === 'up' ? 0 : HEIGHT * 0.3}
				width={BAR}
				height={b.status === 'up' ? HEIGHT : HEIGHT * 0.7}
				rx="2"
				style={b.status === 'paused'
					? 'fill: none; stroke: var(--status-paused)'
					: `fill: var(--status-${b.status})`}
			>
				<title>{fmt.format(new Date(b.time))} · {word(b.status)}</title>
			</rect>
		{/each}
	</svg>
</div>
