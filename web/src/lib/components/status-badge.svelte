<script lang="ts">
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import CircleX from '@lucide/svelte/icons/circle-x';
	import Clock from '@lucide/svelte/icons/clock';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import Wrench from '@lucide/svelte/icons/wrench';
	import CirclePause from '@lucide/svelte/icons/circle-pause';
	import type { components } from '#lib/api/schema.js';
	import { t } from '#lib/strings.js';

	// text replaces the status word, e.g. "Down for 12 min". 'warning' is not a monitor
	// status: it marks a row that needs a look while nothing is down.
	type Props = { status: components['schemas']['MonitorStatus'] | 'warning'; text?: string };
	let { status, text }: Props = $props();

	// Colour always comes with an icon and text. The chip background is the status colour
	// mixed into the card colour, opaque, so the text contrast does not depend on what is
	// behind the chip.
	const look = {
		up: { icon: CircleCheck, cls: 'text-status-up', color: 'var(--status-up)' },
		down: { icon: CircleX, cls: 'text-status-down', color: 'var(--status-down)' },
		pending: { icon: Clock, cls: 'text-status-pending', color: 'var(--status-pending)' },
		maintenance: {
			icon: Wrench,
			cls: 'text-status-maintenance',
			color: 'var(--status-maintenance)'
		},
		paused: { icon: CirclePause, cls: 'text-status-paused', color: 'var(--status-paused)' },
		warning: { icon: TriangleAlert, cls: 'text-status-pending', color: 'var(--status-pending)' }
	};
	const Icon = $derived(look[status].icon);
</script>

<span
	class="status-chip inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-sm font-medium whitespace-nowrap {look[
		status
	].cls}"
	style="--chip: {look[status].color}"
>
	<Icon class="size-4" aria-hidden="true" />{text ??
		(status === 'warning' ? t.overview.warn : t.status[status])}
</span>

<style>
	.status-chip {
		background: color-mix(in srgb, var(--chip) 10%, var(--card));
	}
	:global(.dark) .status-chip {
		background: color-mix(in srgb, var(--chip) 14%, var(--card));
	}
</style>
