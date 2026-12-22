<script lang="ts">
	import type { Snippet } from 'svelte';

	type Props = { title: string; description?: string; children: Snippet };
	let { title, description, children }: Props = $props();
</script>

<!-- Title on the left and fields on the right; stacked on small screens. -->
<section
	class="grid grid-cols-1 gap-4 border-b px-4 py-6 sm:px-6 xl:grid-cols-[15rem_minmax(0,40rem)] xl:gap-10"
>
	<div class="grid max-w-xl content-start gap-1">
		<h2 class="font-medium">{title}</h2>
		{#if description}<p class="text-sm text-muted-foreground">{description}</p>{/if}
	</div>
	<div class="max-w-2xl min-w-0">{@render children()}</div>
</section>
