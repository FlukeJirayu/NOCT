<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import Plus from '@lucide/svelte/icons/plus';
	import Search from '@lucide/svelte/icons/search';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { Causes } from '#lib/causes.svelte.js';
	import type { components } from '#lib/api/schema.js';
	import BulkBar from '#lib/components/bulk-bar.svelte';
	import DeleteMonitorDialog from '#lib/components/delete-monitor-dialog.svelte';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import MonitorRow from '#lib/components/monitor-row.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import {
		alertsNobody,
		filterMonitors,
		pickedMonitors,
		tickedAfterAction,
		tickedAfterFilter
	} from '#lib/monitor-list.js';
	import { deleteMonitor, monitors, setPaused } from '#lib/monitors.svelte.js';
	import { locale, t } from '#lib/strings.js';

	type Status = components['schemas']['MonitorStatus'];

	let deleting = $state<{ id: number; name: string } | null>(null);
	let deleteOpen = $state(false);
	let query = $state('');
	let tag = $state<string | null>(null);
	let notAlerting = $state(false);

	$effect(() => monitors.use());

	// Down first, then the ones that need attention, healthy and paused last.
	const rank: Record<Status, number> = { down: 0, pending: 1, up: 2, maintenance: 3, paused: 4 };
	const filterOrder: Status[] = ['down', 'pending', 'up', 'maintenance', 'paused'];
	// The overview links here with ?status=
	let status = $state(filterOrder.find((s) => s === page.url.searchParams.get('status')) ?? null);

	// A selected filter stays visible even when nothing matches it any more.
	const tags = $derived(
		[...new Set([...monitors.items.flatMap((m) => m.tags), ...(tag ? [tag] : [])])].sort()
	);
	const counts = $derived(
		monitors.items.reduce<Partial<Record<Status, number>>>(
			(acc, m) => ((acc[m.status] = (acc[m.status] ?? 0) + 1), acc),
			{}
		)
	);
	const notAlertingCount = $derived(monitors.items.filter(alertsNobody).length);
	const visible = $derived(
		filterMonitors(monitors.items, { q: query, status, tag, notAlerting }).toSorted(
			(a, b) =>
				rank[a.status] - rank[b.status] || a.name.localeCompare(b.name, locale, { numeric: true })
		)
	);
	let ticked = $state<number[]>([]);
	const picked = $derived(pickedMonitors(visible, ticked));
	const allPicked = $derived(picked.length > 0 && picked.length === visible.length);
	let selectAll = $state<HTMLElement | null>(null);
	$effect(() => {
		void [query, status, tag, notAlerting];
		untrack(() => (ticked = tickedAfterFilter(visible, ticked)));
	});
	const causes = new Causes();
	const troubledKey = $derived(
		monitors.items
			.filter((m) => m.status === 'down' || m.status === 'pending')
			.map((m) => `${m.id}:${m.status}`)
			.join()
	);
	$effect(() => {
		void troubledKey; // not on every beat
		return untrack(() =>
			causes.load(monitors.items.filter((m) => m.status === 'down' || m.status === 'pending'))
		);
	});
	const filtered = $derived(!!(query.trim() || status || tag || notAlerting));

	let actionError = $state('');
	async function toggle(id: number, name: string, paused: boolean) {
		actionError = '';
		if (!(await setPaused(id, !paused))) actionError = t.monitor.updateFailed(name);
	}

	function clear() {
		query = '';
		status = null;
		tag = null;
		notAlerting = false;
	}
</script>

<main class="page">
	<PageHeader
		title={t.home.title}
		subtitle={monitors.loaded && monitors.items.length
			? t.dashboard.subtitle(monitors.items.length)
			: undefined}
	>
		{#if monitors.loaded && !monitors.connected}
			<p role="status" class="text-sm text-muted-foreground">{t.home.reconnecting}</p>
		{/if}
		<Button href={resolve('/monitors/new')}><Plus />{t.monitor.add}</Button>
	</PageHeader>

	{#if actionError}
		<p role="alert" class="sticky top-2 z-10 panel px-4 py-3 text-sm break-words text-destructive">
			{actionError}
		</p>
	{/if}

	{#if !monitors.loaded && monitors.failed}
		<div class="panel">
			<LoadFailed
				text={t.home.loadFailed}
				detail={t.errors.pageFailedBody}
				onretry={() => monitors.refetch()}
			/>
		</div>
	{:else if !monitors.loaded}
		<div class="divide-y overflow-hidden panel" aria-busy="true" aria-label={t.home.loading}>
			{#each { length: 6 }, i (i)}
				<div class="flex items-center gap-4 px-4 py-4 sm:px-4.5">
					<Skeleton class="h-4 w-48" /><Skeleton class="h-4 w-16" /><Skeleton class="h-6 flex-1" />
				</div>
			{/each}
		</div>
	{:else if monitors.items.length === 0}
		<div class="panel px-4 py-20 text-center">
			<p class="mb-4 text-muted-foreground">{t.dashboard.emptyHint}</p>
			<Button variant="outline" href={resolve('/monitors/new')}>
				<Plus />{t.dashboard.addFirst}
			</Button>
		</div>
	{:else}
		<div class="flex flex-wrap items-center gap-2">
			<div class="relative w-full sm:w-64">
				<Search
					class="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
					aria-hidden="true"
				/>
				<Input
					type="search"
					bind:value={query}
					placeholder={t.dashboard.search}
					aria-label={t.dashboard.search}
					class="pl-8"
				/>
			</div>
			<div class="flex flex-wrap gap-1" role="group" aria-label={t.dashboard.statusFilter}>
				<Button
					size="sm"
					variant={status === null ? 'secondary' : 'ghost'}
					aria-pressed={status === null}
					onclick={() => (status = null)}
				>
					{t.dashboard.all} <span class="tabular-nums">{monitors.items.length}</span>
				</Button>
				{#each filterOrder.filter((s) => counts[s] || status === s) as s (s)}
					<Button
						size="sm"
						variant={status === s ? 'secondary' : 'ghost'}
						aria-pressed={status === s}
						onclick={() => (status = status === s ? null : s)}
					>
						<span
							class="size-2 rounded-full"
							style="background: var(--status-{s})"
							aria-hidden="true"
						></span>
						{t.status[s]} <span class="tabular-nums">{counts[s] ?? 0}</span>
					</Button>
				{/each}
			</div>
			{#if notAlertingCount || notAlerting}
				<Button
					size="sm"
					variant={notAlerting ? 'secondary' : 'ghost'}
					aria-pressed={notAlerting}
					onclick={() => (notAlerting = !notAlerting)}
				>
					<TriangleAlert class="text-status-pending" aria-hidden="true" />
					{t.dashboard.notAlerting} <span class="tabular-nums">{notAlertingCount}</span>
				</Button>
			{/if}
			{#if tags.length}
				<div class="flex flex-wrap gap-1" role="group" aria-label={t.dashboard.tagFilter}>
					{#each tags as tg (tg)}
						<Button
							size="sm"
							variant={tag === tg ? 'secondary' : 'outline'}
							aria-pressed={tag === tg}
							onclick={() => (tag = tag === tg ? null : tg)}
						>
							#{tg}
						</Button>
					{/each}
				</div>
			{/if}
			{#if filtered && visible.length}
				<Button size="sm" variant="ghost" onclick={clear}>{t.dashboard.clearFilters}</Button>
			{/if}
			<p class="ml-auto text-sm text-muted-foreground" aria-live="polite">
				{t.dashboard.summary(visible.length, monitors.items.length)}
			</p>
		</div>

		{#if visible.length === 0}
			<div class="panel px-4 py-16 text-center">
				<p class="mb-3 text-muted-foreground">{t.dashboard.noMatch}</p>
				<Button variant="outline" onclick={clear}>{t.dashboard.clearFilters}</Button>
			</div>
		{:else}
			<div class="overflow-hidden panel">
				<label class="flex min-h-11 cursor-pointer items-center border-b text-sm">
					<span class="flex w-11 shrink-0 justify-center">
						<Checkbox
							bind:ref={selectAll}
							bind:checked={
								() => allPicked, (on: boolean) => (ticked = on ? visible.map((m) => m.id) : [])
							}
							bind:indeterminate={() => picked.length > 0 && !allPicked, () => {}}
						/>
					</span>
					<span class="pl-1">{t.bulk.selectAll(visible.length)}</span>
				</label>
				<ul class="divide-y">
					{#each visible as m (m.id)}
						<MonitorRow
							{m}
							cause={causes.of(m)}
							selected={ticked.includes(m.id)}
							onselect={(on) =>
								(ticked = on ? [...ticked, m.id] : ticked.filter((x) => x !== m.id))}
							ontoggle={() => toggle(m.id, m.name, m.status === 'paused')}
							ondelete={() => {
								deleting = { id: m.id, name: m.name };
								deleteOpen = true;
							}}
						/>
					{/each}
				</ul>
			</div>
		{/if}
	{/if}

	<BulkBar
		{picked}
		returnTo={selectAll}
		onclear={() => (ticked = [])}
		ondone={(acted: number[], retry: number[]) =>
			(ticked = tickedAfterAction(ticked, acted, retry))}
	/>
</main>

{#if deleting}
	{const { id, name } = $derived(deleting)}
	<DeleteMonitorDialog {name} bind:open={deleteOpen} ondelete={() => deleteMonitor(id)} />
{/if}
