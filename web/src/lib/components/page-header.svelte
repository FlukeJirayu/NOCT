<script lang="ts">
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import type { Snippet } from 'svelte';
	import LiveStatus from '#lib/components/live-status.svelte';
	import SearchTrigger from '#lib/components/search-trigger.svelte';
	import { Button } from '#lib/components/ui/button/index.js';

	type Props = {
		title: string;
		subtitle?: string;
		back?: { href: string; label: string };
		children?: Snippet; // actions on the right
	};
	let { title, subtitle, back, children }: Props = $props();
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
	<!-- On phones the actions go below a title that they would leave too little space. -->
	<div class="min-w-0 flex-1 max-sm:basis-40">
		<h1 class="text-lg font-semibold wrap-anywhere sm:truncate" {title}>{title}</h1>
		{#if subtitle}<p class="truncate text-sm text-muted-foreground" title={subtitle}>
				{subtitle}
			</p>{/if}
	</div>
	<!-- Smaller screens have them in the top bar. -->
	<div class="hidden items-center gap-3 lg:flex"><SearchTrigger /><LiveStatus /></div>
	{@render children?.()}
</div>
