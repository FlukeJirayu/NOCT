<script lang="ts">
	import type { components } from '#lib/api/schema.js';
	import { statusLook } from '#lib/status-look.js';
	import { t } from '#lib/strings.js';

	// text replaces the status word, e.g. "Down for 12 min". 'warning' is not a monitor
	// status: it marks a row that needs a look while nothing is down. 'resolved' and 'ended' mark
	// an outage that is over.
	type Props = {
		status: components['schemas']['MonitorStatus'] | 'warning' | 'resolved' | 'ended';
		text?: string;
		icon?: typeof statusLook.up.icon; // in place of the status's own
	};
	let { status, text, icon }: Props = $props();

	const words = {
		...t.status,
		warning: t.overview.warn,
		resolved: t.incidents.recovered,
		ended: t.incidents.states.resolved
	};
	const Icon = $derived(icon ?? statusLook[status].icon);
</script>

<span
	class="status-chip inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-sm font-medium whitespace-nowrap {statusLook[
		status
	].cls}"
	style="--chip: {statusLook[status].color}"
>
	<Icon class="size-4 shrink-0" aria-hidden="true" /><span class="truncate">
		{text ?? words[status]}
	</span>
</span>

<style>
	.status-chip {
		background: color-mix(in srgb, var(--chip) 10%, var(--card));
	}
	:global(.dark) .status-chip {
		background: color-mix(in srgb, var(--chip) 14%, var(--card));
	}
</style>
