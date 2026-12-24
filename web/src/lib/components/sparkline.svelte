<script lang="ts">
	import { sparkPath, sparkRange, splitPartial } from '#lib/trend.js';

	// A small trend line with no axes; null is a gap. Decorative unless label describes it.
	// scale is what the bottom and the top stand for; by default the line fills the height.
	type Props = {
		values: (number | null)[];
		label?: string;
		scale?: { min: number; max: number };
		partial?: boolean[]; // points that cover less time than the others: dashed
	};
	let { values, label, scale = sparkRange(values) ?? undefined, partial = [] }: Props = $props();
	const W = 200;
	const H = 32;
	const parts = $derived(splitPartial(values, partial));
</script>

<svg
	viewBox="0 -2 {W} {H + 4}"
	preserveAspectRatio="none"
	class="block h-9 w-full text-chart-1"
	role={label ? 'img' : undefined}
	aria-label={label}
	aria-hidden={label ? undefined : 'true'}
>
	{#each [parts.full, parts.rest] as line, i (i)}
		<path
			d={sparkPath(line, W, H, scale ?? null)}
			fill="none"
			stroke="currentColor"
			stroke-width="2"
			stroke-dasharray={i ? '2 4' : undefined}
			stroke-linejoin="round"
			stroke-linecap="round"
			vector-effect="non-scaling-stroke"
		/>
	{/each}
</svg>
