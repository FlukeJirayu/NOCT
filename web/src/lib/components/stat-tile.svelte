<script lang="ts">
	import type { Component } from 'svelte';

	// One number on the overview. The whole tile is a link to the list behind the number.
	type Props = {
		label: string;
		value: string | number;
		sub?: string;
		// Shown after sub and never cut, e.g. "and 2 more" after a long name.
		tail?: string;
		href: string;
		icon: Component<{ class?: string; 'aria-hidden'?: 'true' }>;
		// Colours the icon; with strong, the number too. Status colours are never the only
		// signal: the label says what the number counts.
		tone?: 'up' | 'down' | 'pending';
		strong?: boolean;
		class?: string;
	};
	let {
		label,
		value,
		sub,
		tail,
		href,
		icon: Icon,
		tone,
		strong,
		class: cls = ''
	}: Props = $props();

	const colour = { up: 'text-status-up', down: 'text-status-down', pending: 'text-status-pending' };
</script>

<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- the caller passes a resolve()d href -->
<a {href} class="block min-w-0 panel px-4 py-3.5 hover:bg-muted {cls}">
	<span class="flex items-center gap-1.5">
		<Icon
			class="size-3.5 shrink-0 {tone ? colour[tone] : 'text-muted-foreground'}"
			aria-hidden="true"
		/>
		<span
			class="truncate text-xs leading-5 text-muted-foreground in-[:lang(en)]:font-mono in-[:lang(en)]:tracking-wider in-[:lang(en)]:uppercase"
		>
			{label}
		</span>
	</span>
	<span
		class="mt-2 block text-[1.625rem] leading-[2.125rem] font-semibold tabular-nums {strong && tone
			? colour[tone]
			: ''}"
	>
		{value}
	</span>
	{#if sub}
		<span class="mt-0.5 flex gap-1 text-[0.8125rem] text-muted-foreground tabular-nums">
			<span class="truncate">{sub}</span>
			{#if tail}<span class="shrink-0">{tail}</span>{/if}
		</span>
	{/if}
</a>
