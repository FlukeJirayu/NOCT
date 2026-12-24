<script lang="ts">
	import { partStyle } from '#lib/ram-bar.js';

	// Parts of one whole, side by side. Hidden from screen readers: the legend that the
	// caller puts below says the same in text. The outline shows where the bar ends, because
	// the free part is close to the card's colour.
	let { parts }: { parts: { color: string; share: number; title?: string }[] } = $props();
</script>

<div
	class="my-4 flex h-2 gap-0.5 rounded-xs outline outline-offset-2 outline-foreground/50"
	aria-hidden="true"
>
	{#each parts as p (p.color)}
		{#if p.share > 0}
			<div class="rounded-xs {p.color}" style={partStyle(p.share)} title={p.title}></div>
		{/if}
	{/each}
</div>
