<script lang="ts">
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import type { Snippet } from 'svelte';
	import { Button } from '#lib/components/ui/button/index.js';

	type Props = {
		title: string;
		subtitle?: string;
		meta?: Snippet; // in place of subtitle, when it needs markup
		back?: { href: string; label: string };
		children?: Snippet; // status and actions on the right
	};
	let { title, subtitle, meta, back, children }: Props = $props();
</script>

<!-- Sits in a `page`; the negative margin takes the bar back to the page edges. -->
<div
	class="-mx-4 mb-1 flex min-h-16 flex-wrap items-center gap-x-3 gap-y-2 border-b px-4 py-3 sm:-mx-6 sm:px-6"
>
	{#if back}
		<Button
			variant="ghost"
			size="icon-sm"
			class="-ml-2"
			href={back.href}
			aria-label={back.label}
			title={back.label}
		>
			<ArrowLeft />
		</Button>
	{/if}
	<div class="min-w-0 flex-1">
		<h1 class="text-lg font-semibold wrap-anywhere sm:truncate" {title}>{title}</h1>
		{#if meta}
			<div class="text-[0.8125rem] text-muted-foreground">{@render meta()}</div>
		{:else if subtitle}<p class="truncate text-sm text-muted-foreground" title={subtitle}>
				{subtitle}
			</p>{/if}
	</div>
	{@render children?.()}
</div>
