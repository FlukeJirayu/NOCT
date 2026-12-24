<script lang="ts">
	import { sparkPath } from '#lib/trend.js';

	// A small trend line with no axes. Decorative: the card states the number in text.
	let { values }: { values: number[] } = $props();
	const W = 200;
	const H = 32;
</script>

<svg
	viewBox="0 -2 {W} {H + 4}"
	preserveAspectRatio="none"
	class="block h-9 w-full text-chart-1"
	aria-hidden="true"
>
	<path
		d={sparkPath(values, W, H)}
		fill="none"
		stroke="currentColor"
		stroke-width="2"
		stroke-linejoin="round"
		vector-effect="non-scaling-stroke"
	/>
</svg>
