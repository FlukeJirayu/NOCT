<script lang="ts">
	import { resolve } from '$app/paths';
	import CirclePause from '@lucide/svelte/icons/circle-pause';
	import CirclePlus from '@lucide/svelte/icons/circle-plus';
	import RefreshCw from '@lucide/svelte/icons/refresh-cw';
	import WifiOff from '@lucide/svelte/icons/wifi-off';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { monitors } from '#lib/monitors.svelte.js';
	import { locale, t } from '#lib/strings.js';

	const L = t.live;
	const clock = new Intl.DateTimeFormat(locale, { timeStyle: 'short' });
	const kind = $derived(monitors.kind);
	const icons = {
		connecting: RefreshCw,
		reconnecting: RefreshCw,
		disconnected: WifiOff,
		paused: CirclePause,
		none: CirclePlus
	};
	const at = $derived(
		monitors.old && kind !== 'unhealthy' && monitors.updatedAt !== null
			? clock.format(monitors.updatedAt)
			: null
	);
	const more = $derived(
		[at && L.updated(at), kind === 'paused' && L.pausedHint].filter(Boolean).join('. ')
	);
	const counted = $derived(
		kind === 'down' || kind === 'warning' || kind === 'unknown' || kind === 'maintenance'
			? kind
			: null
	);
	const filter = $derived(counted && monitors.counts.filter);
</script>

<!-- The text is cut on a narrow phone; the name and the title have all of it. -->
<a
	href={kind === 'unhealthy'
		? resolve('/')
		: resolve(filter ? `/monitors?status=${filter}` : '/monitors')}
	class="flex min-h-11 min-w-0 items-center rounded-md whitespace-nowrap lg:min-h-8 [&>:first-child]:min-w-0"
	aria-label="{L.label}: {monitors.text}{more && `, ${more}`}"
	title={[monitors.text, more].filter(Boolean).join(', ')}
>
	<StatusBadge
		status={counted ?? (kind === 'up' ? 'up' : kind === 'unhealthy' ? 'warning' : 'paused')}
		icon={kind in icons ? icons[kind as keyof typeof icons] : undefined}
		text={monitors.text}
	/>
	{#if at}<span class="ml-1.5 text-xs text-muted-foreground max-[22rem]:hidden">{at}</span>{/if}
</a>
