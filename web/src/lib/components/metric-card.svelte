<script lang="ts">
	import type { Snippet } from 'svelte';
	import Minus from '@lucide/svelte/icons/minus';
	import TrendingDown from '@lucide/svelte/icons/trending-down';
	import TrendingUp from '@lucide/svelte/icons/trending-up';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import { t } from '#lib/strings.js';

	// One measure on the overview: the number now, its change from the period before, and a
	// small chart. delta is omitted when there is not enough history to compare.
	type Props = {
		title: string;
		value?: string | number;
		unit?: string;
		sub?: string;
		delta?: { n: number; text: string; label: string } | null;
		href?: string;
		message?: string; // shown in place of the number, e.g. after a failure
		loading?: boolean;
		class?: string;
		children?: Snippet; // the chart
	};
	let {
		title,
		value,
		unit,
		sub,
		delta,
		href,
		message,
		loading,
		class: cls = '',
		children
	}: Props = $props();
</script>

<!-- eslint-disable svelte/no-navigation-without-resolve -- the caller passes a resolve()d href -->
<section class="min-w-0 panel p-4 {cls}" aria-busy={loading}>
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
	{#if loading}
		<span class="sr-only">{t.home.loading}</span>
		<Skeleton class="mt-2 h-7 w-24" />
		<Skeleton class="mt-2 h-4 w-40" />
		<Skeleton class="mt-2 h-9" />
	{:else if message}
		<p class="mt-2 text-sm text-muted-foreground">{message}</p>
	{:else}
		<svelte:element
			this={href ? 'a' : 'p'}
			{href}
			aria-label={href
				? `${title}: ${value}${unit ? ` ${unit}` : ''}${sub ? `, ${sub}` : ''}`
				: undefined}
			class="mt-1 block text-[1.625rem] leading-[2.125rem] font-semibold tabular-nums {href
				? 'hover:underline'
				: ''}"
		>
			{value}
			{#if unit}<span class="text-[0.9375rem] text-muted-foreground">{unit}</span>{/if}
		</svelte:element>
		{#if sub}
			<p class="text-[0.8125rem] wrap-anywhere text-muted-foreground tabular-nums">{sub}</p>
		{/if}
		{#if children}<div class="mt-2">{@render children()}</div>{/if}
	{/if}
</section>
