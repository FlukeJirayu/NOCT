<script lang="ts">
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import CircleX from '@lucide/svelte/icons/circle-x';
	import Clock from '@lucide/svelte/icons/clock';
	import Wrench from '@lucide/svelte/icons/wrench';
	import CirclePause from '@lucide/svelte/icons/circle-pause';
	import type { components } from '#lib/api/schema.js';
	import { t } from '#lib/strings.js';

	// text replaces the status word, e.g. "Down for 12 min".
	type Props = { status: components['schemas']['MonitorStatus']; text?: string };
	let { status, text }: Props = $props();

	// Colour always comes with an icon and text.
	const look = {
		up: { icon: CircleCheck, cls: 'text-status-up' },
		down: { icon: CircleX, cls: 'text-status-down' },
		pending: { icon: Clock, cls: 'text-status-pending' },
		maintenance: { icon: Wrench, cls: 'text-status-maintenance' },
		paused: { icon: CirclePause, cls: 'text-status-paused' }
	};
	const Icon = $derived(look[status].icon);
</script>

<span
	class="inline-flex items-center gap-1 text-sm font-medium whitespace-nowrap {look[status].cls}"
>
	<Icon class="size-4" aria-hidden="true" />{text ?? t.status[status]}
</span>
