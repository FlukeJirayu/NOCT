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
		name?: string; // what the number belongs to; part of the link
		sub?: string;
		// basis is what it is compared with, and label the same in full.
		delta?: { n: number; text: string; basis: string; label: string } | null;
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
		name,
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
	<div class="flex flex-wrap items-start justify-between gap-x-2">
		<div class="min-w-0">
			<h2 class="text-[0.8125rem] text-muted-foreground">{title}</h2>
			{#if !loading && !message}
				<svelte:element
					this={href ? 'a' : 'p'}
					{href}
					aria-label={href
						? `${title}: ${name ? `${name}, ` : ''}${value}${unit ? ` ${unit}` : ''}`
						: undefined}
					class="mt-1 block {href ? 'hover:underline' : ''}"
				>
					<span class="block text-[1.625rem] leading-[2.125rem] font-semibold tabular-nums">
						{value}
						{#if unit}<span class="text-[0.9375rem] text-muted-foreground">{unit}</span>{/if}
					</span>
					{#if name}
						<span class="block text-sm font-medium wrap-anywhere text-link">{name}</span>
					{/if}
				</svelte:element>
			{/if}
		</div>
		{#if delta && !message}
			<!-- Neutral colour: a change is not a status, and red is kept for 'down'. -->
			<div
				class="ml-auto shrink-0 text-right text-xs leading-5 whitespace-nowrap text-muted-foreground"
				title={delta.label}
			>
				<span class="inline-flex items-center gap-1 rounded-md bg-muted px-1.5 tabular-nums">
					{#if delta.n > 0}<TrendingUp class="size-3.5" aria-hidden="true" />
					{:else if delta.n < 0}<TrendingDown class="size-3.5" aria-hidden="true" />
					{:else}<Minus class="size-3.5" aria-hidden="true" />{/if}
					{delta.text}<span class="sr-only">, {delta.label}</span>
				</span>
				<span class="mt-0.5 block" aria-hidden="true">{delta.basis}</span>
			</div>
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
		{#if sub}<p class="text-[0.8125rem] text-muted-foreground tabular-nums">{sub}</p>{/if}
		{#if children}<div class="mt-2">{@render children()}</div>{/if}
	{/if}
</section>
