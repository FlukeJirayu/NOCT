<script lang="ts">
	import { sparkPath } from '#lib/trend.js';

	// A small trend line with no axes; null is a gap. Decorative unless label describes it.
	let { values, label }: { values: (number | null)[]; label?: string } = $props();
	const W = 200;
	const H = 32;
</script>

<svg
	viewBox="0 -2 {W} {H + 4}"
	preserveAspectRatio="none"
	class="block h-9 w-full text-chart-1"
	role={label ? 'img' : undefined}
	aria-label={label}
	aria-hidden={label ? undefined : 'true'}
>
	<path
		d={sparkPath(values, W, H)}
		fill="none"
		stroke="currentColor"
		stroke-width="2"
		stroke-linejoin="round"
		stroke-linecap="round"
		vector-effect="non-scaling-stroke"
	/>
</svg>
