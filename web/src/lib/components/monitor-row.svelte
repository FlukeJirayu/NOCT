<script module lang="ts">
	import { locale } from '#lib/strings.js';

	// The header row of the list has the same columns. No column takes its width from its
	// content, so header and rows stay aligned.
	export const columns =
		'lg:grid lg:grid-cols-[2.75rem_minmax(0,1fr)_9rem_3.25rem_5.5rem_4.75rem_4rem_2.75rem] lg:gap-x-3 xl:grid-cols-[2.75rem_minmax(0,5fr)_minmax(0,4fr)_4.5rem_8rem_7.25rem_minmax(0,3fr)_4.25rem] xl:gap-x-4';

	const DAY = 24 * 60 * 60 * 1000;
	const clock = new Intl.DateTimeFormat(locale, { timeStyle: 'short' });
	const day = new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'short' });
	const full = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'medium' });
</script>

<script lang="ts">
	import { resolve } from '$app/paths';
	import { DropdownMenu } from 'bits-ui';
	import Ellipsis from '@lucide/svelte/icons/ellipsis';
	import Pause from '@lucide/svelte/icons/pause';
	import Pin from '@lucide/svelte/icons/pin';
	import PinOff from '@lucide/svelte/icons/pin-off';
	import Play from '@lucide/svelte/icons/play';
	import Pencil from '@lucide/svelte/icons/pencil';
	import CircleStop from '@lucide/svelte/icons/circle-stop';
	import Wrench from '@lucide/svelte/icons/wrench';
	import Trash from '@lucide/svelte/icons/trash-2';
	import { causeText, spanText, type Cause } from '#lib/causes.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import HeartbeatBar from '#lib/components/heartbeat-bar.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { untilText } from '#lib/maintenance.js';
	import { alertsNobody, shownStatus } from '#lib/monitor-list.js';
	import { t } from '#lib/strings.js';

	type Props = {
		m: components['schemas']['MonitorSummary'];
		cause?: Cause; // why and since when, for a monitor that is not up
		wide: boolean; // the list is a table, not cards
		selected: boolean;
		onselect: (on: boolean) => void;
		ontoggle: () => void;
		onpin: () => void;
		onmaintenance: () => void; // start it, or end the active one
		ondelete: () => void;
	};
	let { m, cause, wide, selected, onselect, ontoggle, onpin, onmaintenance, ondelete }: Props =
		$props();
	const window = $derived(m.maintenance?.active ? m.maintenance : null);
	const status = $derived(shownStatus(m));
	const known = $derived(status === 'unknown' ? undefined : cause);
	const paused = $derived(m.status === 'paused');
	const cell = $derived(wide ? 'cell' : undefined);
	const checked = $derived(m.lastCheckedAt ? new Date(m.lastCheckedAt) : null);
	const alertNote = $derived(
		m.alerts !== 'ok' && alertsNobody(m) ? t.monitor.alerts[m.alerts] : undefined
	);
	const item =
		'flex h-10 cursor-default items-center gap-2 rounded-sm px-2.5 text-sm outline-none select-none data-highlighted:bg-accent [&_svg]:size-4';
</script>

<!-- The link covers the whole row (its ::after). What has its own click or tooltip is above it,
     on z-1. The scroll margin keeps a focused row clear of the bar for the selected monitors.
     On phones the row is a card: the cells that hold several parts dissolve into its grid. -->
<div
	role={wide ? 'row' : 'listitem'}
	class="relative flex items-center **:scroll-mb-56 lg:min-h-16 {columns} {selected
		? 'bg-muted hover:bg-accent'
		: status === 'down'
			? 'row-down hover:bg-muted'
			: 'hover:bg-muted'}"
>
	<div role={cell} class="relative z-1 flex shrink-0 self-stretch">
		<!-- The label makes the target as tall as the row and 44px wide. -->
		<label class="flex min-h-11 w-11 cursor-pointer items-center justify-center">
			<Checkbox checked={selected} onCheckedChange={onselect} aria-label={t.bulk.select(m.name)} />
		</label>
	</div>
	<div
		role={wide ? 'presentation' : undefined}
		class="grid min-h-16 min-w-0 flex-1 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-5 gap-y-2 py-3 pl-1 lg:contents"
	>
		<div role={wide ? 'rowheader' : undefined} class="min-w-0 max-[23rem]:col-span-2 lg:py-3">
			<a
				href={resolve('/monitors/[id]', { id: String(m.id) })}
				class="outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-ring"
			>
				<span
					class="relative z-1 block font-semibold wrap-anywhere lg:truncate {paused
						? 'text-muted-foreground'
						: ''}"
					title={m.name}
				>
					{#if m.pinned}
						<span class="sr-only">{t.monitor.pinned}</span>
						<Pin
							class="mr-0.5 inline size-3.5 align-[-0.125em] text-muted-foreground"
							aria-hidden="true"
						/>
					{/if}
					{m.name}
				</span>
				<span
					class="relative z-1 block truncate text-[0.8125rem] text-muted-foreground"
					title={m.target}
				>
					<span class="lg:hidden">{`${t.typeShort[m.type]} · `}</span>{m.target}
				</span>
			</a>
			{#if m.tags.length}
				<span class="mt-1 flex flex-wrap gap-1">
					{#each [...new Set(m.tags)] as tag (tag)}<Badge
							variant="secondary"
							class="max-w-full px-1.5 py-0 text-[11px]"
						>
							<span class="relative z-1 truncate" title={tag}>{tag}</span>
						</Badge>{/each}
				</span>
			{/if}
		</div>
		<div
			role={cell}
			class="min-w-0 max-lg:contents lg:flex lg:flex-wrap lg:items-center lg:gap-1 lg:py-3"
		>
			<span class="flex justify-self-end max-[23rem]:col-span-2 max-[23rem]:justify-self-start">
				<StatusBadge
					{status}
					text={known ? t.dashboard.forSpan(t.status[status], spanText(known.time)) : undefined}
				/>
			</span>
			{#if alertNote}
				<span class="col-span-2 flex"><StatusBadge status="warning" text={alertNote} /></span>
			{/if}
			{#if window && m.status !== 'maintenance'}
				<span class="col-span-2 flex"><StatusBadge status="maintenance" /></span>
			{/if}
			{#if window}
				<span class="col-span-2 text-[0.8125rem] text-muted-foreground lg:basis-full">
					{t.maintenance.until(untilText(window.until))}{m.status === 'maintenance'
						? ` · ${t.maintenance.lastFailed}`
						: ''}
				</span>
			{/if}
			{#if known?.message}
				<span
					class="col-span-2 text-[0.8125rem] wrap-anywhere lg:basis-full {status === 'down'
						? 'text-status-down'
						: 'text-status-pending'}"
				>
					{causeText(known.message)}
				</span>
			{/if}
		</div>
		<div role={cell} class="truncate text-[0.8125rem] text-muted-foreground max-lg:hidden">
			{t.typeShort[m.type]}
		</div>
		<div
			role={wide ? 'presentation' : undefined}
			class="col-span-2 flex flex-wrap gap-x-1 text-[0.8125rem] text-muted-foreground tabular-nums max-lg:order-last lg:contents"
		>
			<div role={cell} class="min-w-0 max-lg:order-last">
				{#if m.lastResponseMs !== null}
					<span class="lg:hidden">{t.dashboard.last(t.monitor.ms(m.lastResponseMs))}</span>
				{/if}
				<span class="block text-sm text-foreground max-lg:hidden">
					{m.lastResponseMs === null ? '–' : t.monitor.ms(m.lastResponseMs)}
				</span>
				{#if checked}
					<time
						class="relative z-1 max-lg:hidden"
						datetime={m.lastCheckedAt}
						title={t.dashboard.lastChecked(full.format(checked))}
					>
						{(Date.now() - checked.getTime() < DAY ? clock : day).format(checked)}
					</time>
				{/if}
			</div>
			<div role={cell} class="min-w-0">
				{#if m.uptime24h === null}{t.monitor.noData}{:else}
					<span class="text-sm text-foreground">{m.uptime24h}%</span>
					<span class="lg:hidden">{t.dashboard.in24h}</span>
				{/if}
			</div>
		</div>
		<div role={cell} class="relative z-1 col-span-2 min-w-0 lg:col-span-1">
			<!-- For the mouse only: each bar has a tooltip, and a click still opens the monitor. -->
			<a href={resolve('/monitors/[id]', { id: String(m.id) })} tabindex="-1" class="block">
				<HeartbeatBar beats={m.recent} />
			</a>
		</div>
	</div>
	<div role={cell} class="relative z-1 flex shrink-0">
		<DropdownMenu.Root>
			<DropdownMenu.Trigger>
				{#snippet child({ props })}
					<Button
						{...props}
						variant="ghost"
						size="icon"
						class="mx-1 size-11 shrink-0 text-muted-foreground sm:mx-3 lg:mx-0"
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
					<DropdownMenu.Item class={item} onSelect={onpin}>
						{#if m.pinned}<PinOff />{t.monitor.unpin}{:else}<Pin />{t.monitor.pin}{/if}
					</DropdownMenu.Item>
					{#if window}
						<DropdownMenu.Item class={item} onSelect={onmaintenance}>
							<CircleStop />{t.maintenance.end.menu}
						</DropdownMenu.Item>
					{:else if !paused}
						<DropdownMenu.Item class={item} onSelect={onmaintenance}>
							<Wrench />{t.maintenance.start.action}
						</DropdownMenu.Item>
					{/if}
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
	</div>
</div>
