<script lang="ts">
	import Check from '@lucide/svelte/icons/check';
	import CircleQuestionMark from '@lucide/svelte/icons/circle-question-mark';
	import Pause from '@lucide/svelte/icons/pause';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import Wrench from '@lucide/svelte/icons/wrench';
	import X from '@lucide/svelte/icons/x';

	import type { Cell } from '#lib/status-grid.js';

	let { cells }: { cells: Cell[] } = $props();
</script>

<!-- eslint-disable svelte/no-navigation-without-resolve -- the caller passes resolve()d hrefs -->
<ul class="flex flex-wrap gap-1.5">
	{#each cells as c (c.key)}
		<li>
			<!-- Links are bigger on phones, to be easy to tap. -->
			<svelte:element
				this={c.href ? 'a' : 'span'}
				href={c.href}
				role={c.href ? undefined : 'img'}
				title={c.label}
				aria-label={c.label}
				class="cell {c.state} flex items-center justify-center rounded-md {c.href
					? 'size-11 outline-offset-2 outline-ring hover:outline-2 focus-visible:outline-2 sm:size-7'
					: 'size-7'}"
			>
				<!-- Every state carries an icon, so the colour is never the only signal. -->
				{#if c.state === 'up'}<Check class="size-4" aria-hidden="true" />
				{:else if c.state === 'down'}<X class="size-4" aria-hidden="true" />
				{:else if c.state === 'pending'}<TriangleAlert class="size-4" aria-hidden="true" />
				{:else if c.state === 'unknown'}<CircleQuestionMark class="size-4" aria-hidden="true" />
				{:else if c.state === 'maintenance'}<Wrench class="size-4" aria-hidden="true" />
				{:else if c.state === 'idle'}<Pause class="size-4" aria-hidden="true" />{/if}
			</svelte:element>
		</li>
	{/each}
</ul>

<style>
	.up {
		background: color-mix(in srgb, var(--status-up) 72%, var(--card));
		color: var(--card);
	}
	:global(.dark) .up {
		background: color-mix(in srgb, var(--status-up) 62%, var(--card));
	}
	.down {
		background: var(--status-down);
		color: var(--card);
	}
	.pending {
		background: var(--status-pending);
		color: var(--card);
	}
	.maintenance {
		background: var(--status-maintenance);
		color: var(--card);
	}
	.unknown {
		background: var(--status-unknown);
		color: var(--card);
	}
	.idle {
		background: var(--accent);
		color: var(--muted-foreground);
	}
</style>
