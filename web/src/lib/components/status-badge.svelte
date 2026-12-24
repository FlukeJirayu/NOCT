<script lang="ts">
	import type { components } from '#lib/api/schema.js';
	import { statusLook } from '#lib/status-look.js';
	import { t } from '#lib/strings.js';

	// text replaces the status word, e.g. "Down for 12 min". 'warning' is not a monitor
	// status: it marks a row that needs a look while nothing is down.
	type Props = {
		status: components['schemas']['MonitorStatus'] | 'warning';
		text?: string;
		icon?: typeof statusLook.up.icon; // in place of the status's own
	};
	let { status, text, icon }: Props = $props();

	const Icon = $derived(icon ?? statusLook[status].icon);
</script>

<span
	class="status-chip inline-flex items-center gap-1 rounded-md px-2 py-0.5 text-sm font-medium whitespace-nowrap {statusLook[
		status
	].cls}"
	style="--chip: {statusLook[status].color}"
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
