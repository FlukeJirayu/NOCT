<script lang="ts">
	import { resolve } from '$app/paths';
	import { DropdownMenu } from 'bits-ui';
	import Ellipsis from '@lucide/svelte/icons/ellipsis';
	import Pause from '@lucide/svelte/icons/pause';
	import Play from '@lucide/svelte/icons/play';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash from '@lucide/svelte/icons/trash-2';
	import { causeText, spanText, type Cause } from '#lib/causes.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import HeartbeatBar from '#lib/components/heartbeat-bar.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { alertsNobody } from '#lib/monitor-list.js';
	import { t } from '#lib/strings.js';

	type Props = {
		m: components['schemas']['MonitorSummary'];
		cause?: Cause; // why and since when, for a monitor that is not up
		selected: boolean;
		onselect: (on: boolean) => void;
		ontoggle: () => void;
		ondelete: () => void;
	};
	let { m, cause, selected, onselect, ontoggle, ondelete }: Props = $props();
	const paused = $derived(m.status === 'paused');
	const alertNote = $derived(
		m.alerts !== 'ok' && alertsNobody(m) ? t.monitor.alerts[m.alerts] : undefined
	);
	const item =
		'flex h-10 cursor-default items-center gap-2 rounded-sm px-2.5 text-sm outline-none select-none data-highlighted:bg-accent [&_svg]:size-4';
</script>

<!-- The whole row opens the monitor; pause, edit and delete are in the menu. The scroll
     margin keeps a focused row clear of the bar for the selected monitors. -->
<li
	class="flex items-center **:scroll-mb-56 {selected
		? 'bg-muted'
		: m.status === 'down'
			? 'row-down'
			: ''}"
>
	<!-- The label makes the target as tall as the row and 44px wide. -->
	<label
		class="flex min-h-11 w-11 shrink-0 cursor-pointer items-center justify-center self-stretch"
	>
		<Checkbox checked={selected} onCheckedChange={onselect} aria-label={t.bulk.select(m.name)} />
	</label>
	<a
		href={resolve('/monitors/[id]', { id: String(m.id) })}
		class="grid min-h-16 min-w-0 flex-1 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-5 gap-y-2 py-3 pl-1 -outline-offset-2 {selected
			? 'hover:bg-accent'
			: 'hover:bg-muted'} lg:grid-cols-[minmax(0,15rem)_minmax(0,1fr)_13rem_8.5rem]"
	>
		<span class="min-w-0">
			<span class="block font-semibold wrap-anywhere {paused ? 'text-muted-foreground' : ''}">
				{m.name}
			</span>
			<span class="block truncate text-[0.8125rem] text-muted-foreground">
				{t.typeShort[m.type]} · {m.target}
			</span>
			{#if m.tags.length}
				<span class="mt-1 flex flex-wrap gap-1">
					{#each [...new Set(m.tags)] as tag (tag)}<Badge
							variant="secondary"
							class="px-1.5 py-0 text-[11px]"
						>
							{tag}
						</Badge>{/each}
				</span>
			{/if}
		</span>
		<span class="min-w-0 justify-self-end text-right lg:justify-self-start lg:text-left">
			<span class="flex flex-wrap items-center gap-1">
				<StatusBadge
					status={m.status}
					text={cause ? t.dashboard.forSpan(t.status[m.status], spanText(cause.time)) : undefined}
				/>
				{#if alertNote}
					<span class="flex max-lg:hidden"><StatusBadge status="warning" text={alertNote} /></span>
				{/if}
			</span>
			{#if cause?.message}
				<span
					class="hidden text-[0.8125rem] break-words lg:block {m.status === 'down'
						? 'text-status-down'
						: 'text-status-pending'}"
				>
					{causeText(cause.message)}
				</span>
			{/if}
		</span>
		{#if alertNote}
			<span class="col-span-2 lg:hidden"><StatusBadge status="warning" text={alertNote} /></span>
		{/if}
		{#if cause?.message}
			<span
				class="col-span-2 text-[0.8125rem] break-words lg:hidden {m.status === 'down'
					? 'text-status-down'
					: 'text-status-pending'}"
			>
				{causeText(cause.message)}
			</span>
		{/if}
		<span class="col-span-2 lg:col-span-1"><HeartbeatBar beats={m.recent} /></span>
		<span class="col-span-2 text-[0.8125rem] text-muted-foreground tabular-nums lg:col-span-1">
			{#if m.uptime24h === null}{t.monitor.noData}{:else}
				<span class="text-sm text-foreground">{m.uptime24h}%</span>
				{t.dashboard.in24h}
			{/if}
			{#if m.lastResponseMs !== null}
				<span class="lg:block">{t.dashboard.last(t.monitor.ms(m.lastResponseMs))}</span>
			{/if}
		</span>
	</a>
	<DropdownMenu.Root>
		<DropdownMenu.Trigger>
			{#snippet child({ props })}
				<Button
					{...props}
					variant="ghost"
					size="icon"
					class="mx-1 size-11 shrink-0 text-muted-foreground sm:mx-3"
					aria-label={t.dashboard.actionsFor(m.name)}
				>
					<Ellipsis />
				</Button>
			{/snippet}
		</DropdownMenu.Trigger>
		<DropdownMenu.Portal>
			<DropdownMenu.Content
				align="end"
				sideOffset={4}
				class="z-50 min-w-40 rounded-lg bg-popover p-1 text-popover-foreground shadow-md ring-1 ring-foreground/10 outline-none"
			>
				<DropdownMenu.Item class={item} onSelect={ontoggle}>
					{#if paused}<Play />{t.monitor.resume}{:else}<Pause />{t.monitor.pause}{/if}
				</DropdownMenu.Item>
				<DropdownMenu.Item class={item}>
					{#snippet child({ props })}
						<a {...props} href={resolve('/monitors/[id]/edit', { id: String(m.id) })}>
							<Pencil />{t.monitor.edit}
						</a>
					{/snippet}
				</DropdownMenu.Item>
				<DropdownMenu.Separator class="my-1 h-px bg-border" />
				<DropdownMenu.Item class="{item} text-destructive" onSelect={ondelete}>
					<Trash />{t.monitor.delete}
				</DropdownMenu.Item>
			</DropdownMenu.Content>
		</DropdownMenu.Portal>
	</DropdownMenu.Root>
</li>
