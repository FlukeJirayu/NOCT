<script lang="ts">
	import { resolve } from '$app/paths';
	import Pause from '@lucide/svelte/icons/pause';
	import Play from '@lucide/svelte/icons/play';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash from '@lucide/svelte/icons/trash-2';
	import type { components } from '#lib/api/schema.js';
	import HeartbeatBar from '#lib/components/heartbeat-bar.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { t } from '#lib/strings.js';

	type Props = {
		m: components['schemas']['MonitorSummary'];
		ontoggle: () => void;
		ondelete: () => void;
	};
	let { m, ontoggle, ondelete }: Props = $props();
	const paused = $derived(m.status === 'paused');
</script>

<!-- Down stands out; healthy rows stay quiet. -->
<li
	class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-2 py-3 pr-4 pl-3.5 sm:pr-6 sm:pl-5.5 md:grid-cols-[minmax(0,14rem)_6.5rem_minmax(0,1fr)_7rem_auto]
		{m.status === 'down'
		? 'border-l-2 border-l-status-down bg-status-down/10'
		: 'border-l-2 border-l-transparent'}
		{paused ? 'opacity-60' : ''}"
>
	<div class="min-w-0">
		<a
			href={resolve('/monitors/[id]', { id: String(m.id) })}
			class="block truncate font-medium hover:underline"
		>
			{m.name}
		</a>
		<p class="truncate text-xs text-muted-foreground">{m.target}</p>
		{#if m.tags.length}
			<div class="mt-1 flex flex-wrap gap-1">
				{#each m.tags as tag (tag)}<Badge variant="secondary" class="px-1.5 py-0 text-[11px]">
						{tag}
					</Badge>{/each}
			</div>
		{/if}
	</div>
	<div class="justify-self-end md:justify-self-start"><StatusBadge status={m.status} /></div>
	<div class="col-span-2 md:col-span-1"><HeartbeatBar beats={m.recent} /></div>
	<div class="text-sm text-muted-foreground tabular-nums md:text-right">
		<p>
			{#if m.uptime24h === null}{t.monitor.noData}{:else}<span class="sr-only">
					{t.monitor.uptime24h}
				</span>{m.uptime24h}%{/if}
		</p>
		{#if m.lastResponseMs !== null}<p class="text-xs">{t.monitor.ms(m.lastResponseMs)}</p>{/if}
	</div>
	<div class="flex justify-end gap-0.5" role="group" aria-label={t.dashboard.actionsFor(m.name)}>
		<Button
			variant="ghost"
			size="icon-sm"
			onclick={ontoggle}
			aria-label={paused ? t.monitor.resume : t.monitor.pause}
			title={paused ? t.monitor.resume : t.monitor.pause}
		>
			{#if paused}<Play />{:else}<Pause />{/if}
		</Button>
		<Button
			variant="ghost"
			size="icon-sm"
			href={resolve('/monitors/[id]/edit', { id: String(m.id) })}
			aria-label={t.monitor.edit}
			title={t.monitor.edit}
		>
			<Pencil />
		</Button>
		<Button
			variant="ghost"
			size="icon-sm"
			class="text-destructive"
			onclick={ondelete}
			aria-label={t.monitor.delete}
			title={t.monitor.delete}
		>
			<Trash />
		</Button>
	</div>
</li>
