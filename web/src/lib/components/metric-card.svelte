<script lang="ts">
	import type { Snippet } from 'svelte';
	import Minus from '@lucide/svelte/icons/minus';
	import TrendingDown from '@lucide/svelte/icons/trending-down';
	import TrendingUp from '@lucide/svelte/icons/trending-up';

	// One measure on the overview: the number now, its change from the period before, and a
	// small chart. delta is omitted when there is not enough history to compare.
	type Props = {
		title: string;
		value?: string | number;
		unit?: string;
		sub?: string;
		delta?: { n: number; text: string; label: string } | null;
		href?: string;
		message?: string; // shown in place of the number, e.g. while loading
		children?: Snippet; // the chart
	};
	let { title, value, unit, sub, delta, href, message, children }: Props = $props();
</script>

<!-- eslint-disable svelte/no-navigation-without-resolve -- the caller passes a resolve()d href -->
<section class="panel p-4">
	<div class="flex items-center justify-between gap-2">
		<h2 class="text-[0.8125rem] text-muted-foreground">{title}</h2>
		{#if delta}
			<!-- Neutral colour: a change is not a status, and red is kept for 'down'. -->
			<span
				class="inline-flex items-center gap-1 rounded-md bg-muted px-1.5 text-xs leading-5 text-muted-foreground tabular-nums"
				title={delta.label}
			>
				{#if delta.n > 0}<TrendingUp class="size-3.5" aria-hidden="true" />
				{:else if delta.n < 0}<TrendingDown class="size-3.5" aria-hidden="true" />
				{:else}<Minus class="size-3.5" aria-hidden="true" />{/if}
				{delta.text}<span class="sr-only">, {delta.label}</span>
			</span>
		{/if}
	</div>
	{#if message}
		<p class="mt-2 text-sm text-muted-foreground">{message}</p>
	{:else}
		<svelte:element
			this={href ? 'a' : 'p'}
			{href}
			aria-label={href ? `${title}: ${value}${unit ? ` ${unit}` : ''}` : undefined}
			class="mt-1 block text-[1.625rem] leading-[2.125rem] font-semibold tabular-nums {href
				? 'hover:underline'
				: ''}"
		>
			{value}
			{#if unit}<span class="text-[0.9375rem] text-muted-foreground">{unit}</span>{/if}
		</svelte:element>
		{#if sub}<p class="text-[0.8125rem] text-muted-foreground tabular-nums">{sub}</p>{/if}
		{#if children}<div class="mt-2">{@render children()}</div>{/if}
	{/if}
</section>
