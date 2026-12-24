<script lang="ts">
	import { untrack } from 'svelte';
	import { afterNavigate, goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ArrowUpDown from '@lucide/svelte/icons/arrow-up-down';
	import Plus from '@lucide/svelte/icons/plus';
	import Search from '@lucide/svelte/icons/search';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import X from '@lucide/svelte/icons/x';
	import { Causes } from '#lib/causes.svelte.js';
	import BulkBar from '#lib/components/bulk-bar.svelte';
	import DeleteMonitorDialog from '#lib/components/delete-monitor-dialog.svelte';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import MonitorRow, { columns } from '#lib/components/monitor-row.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import {
		alertsNobody,
		filterMonitors,
		nextSort,
		pickedMonitors,
		sortMonitors,
		statuses,
		tickedAfterAction,
		tickedAfterFilter,
		viewFromUrl,
		viewToUrl,
		type SortKey
	} from '#lib/monitor-list.js';
	import { deleteMonitor, monitors, setPaused } from '#lib/monitors.svelte.js';
	import { statusLook } from '#lib/status-look.js';
	import { locale, t } from '#lib/strings.js';

	let deleting = $state<{ id: number; name: string } | null>(null);
	let deleteOpen = $state(false);
	let query = $state('');
	let tag = $state<string | null>(null);
	let notAlerting = $state(false);

	$effect(() => monitors.use());

	// The status and type filters and the sort order are also in the URL. The overview links here
	// with ?status=
	let view = $state.raw(viewFromUrl(page.url.searchParams));
	const { status, type, sort } = $derived(view);
	// A link to this page, or Back, while it is open. 'goto' is our own change below.
	afterNavigate((nav) => {
		if (nav.type !== 'goto') view = viewFromUrl(page.url.searchParams);
	});
	function show(change: Partial<typeof view>) {
		view = { ...view, ...change };
		void goto(resolve(`/monitors${viewToUrl(page.url.search, view)}`), {
			replace: true,
			reset: false
		});
	}

	// A selected filter stays visible even when nothing matches it any more.
	const tags = $derived(
		[...new Set([...monitors.items.flatMap((m) => m.tags), ...(tag ? [tag] : [])])].sort()
	);
	const counts = $derived(Object.groupBy(monitors.items, (m) => m.status));
	const byType = $derived(Object.groupBy(monitors.items, (m) => m.type));
	const types = $derived(
		(Object.keys(t.typeShort) as (keyof typeof t.typeShort)[]).filter(
			(x) => byType[x] || type === x
		)
	);
	const notAlertingCount = $derived(monitors.items.filter(alertsNobody).length);
	const visible = $derived(
		sortMonitors(
			filterMonitors(monitors.items, { q: query, status, type, tag, notAlerting }),
			sort,
			locale
		)
	);
	let ticked = $state<number[]>([]);
	const picked = $derived(pickedMonitors(visible, ticked));
	const allPicked = $derived(picked.length > 0 && picked.length === visible.length);
	let selectAll = $state<HTMLElement | null>(null);
	$effect(() => {
		void [query, status, type, tag, notAlerting];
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
	const active = '[&_select]:bg-secondary [&_select]:font-medium'; // a select that filters
	const filtered = $derived(!!(query.trim() || status || type || tag || notAlerting));

	let actionError = $state('');
	async function toggle(id: number, name: string, paused: boolean) {
		actionError = '';
		if (!(await setPaused(id, !paused))) actionError = t.monitor.updateFailed(name);
	}

	function clear() {
		query = '';
		tag = null;
		notAlerting = false;
		show({ status: null, type: null });
	}

	// A live update can move the row that has the focus, and the browser drops the focus of an
	// element that moves. Give it back, without scrolling to the row's new place.
	let table = $state<HTMLElement | null>(null);
	let focused: Element | null = null;
	$effect.pre(() => {
		void visible;
		focused = untrack(() => table)?.contains(document.activeElement)
			? document.activeElement
			: null;
	});
	$effect(() => {
		void visible;
		if (focused?.isConnected && focused !== document.activeElement)
			(focused as HTMLElement).focus({ preventScroll: true });
	});
</script>

{#snippet header(key: SortKey)}
	{const dir = $derived(sort?.key === key ? sort.dir : undefined)}
	{const Icon = $derived(dir === 'asc' ? ArrowUp : dir === 'desc' ? ArrowDown : ArrowUpDown)}
	<div
		role="columnheader"
		aria-sort={dir && (dir === 'asc' ? 'ascending' : 'descending')}
		class="min-w-0 max-lg:hidden"
	>
		<!-- The negative margin lines the text up with the cells below. -->
		<button
			type="button"
			class="-mx-1.5 flex min-h-8 items-center gap-1 rounded-md px-1.5 text-left text-[0.8125rem] leading-tight outline-none hover:bg-muted focus-visible:ring-3 focus-visible:ring-ring/50 {dir
				? 'bg-secondary font-semibold'
				: 'font-medium text-muted-foreground'}"
			onclick={() => show({ sort: nextSort(sort, key) })}
		>
			{t.dashboard.columns[key]}
			<Icon class="size-3.5 shrink-0" aria-hidden="true" />
		</button>
	</div>
{/snippet}

{#snippet plain(text: string)}
	<div
		role="columnheader"
		class="min-w-0 text-[0.8125rem] leading-tight font-medium text-muted-foreground max-lg:hidden"
	>
		{text}
	</div>
{/snippet}

<main class="page">
	<PageHeader
		title={t.home.title}
		subtitle={monitors.loaded && monitors.items.length
			? t.dashboard.subtitle(
					monitors.items.length,
					sort ? t.dashboard.columns[sort.key] : undefined
				)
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
			<div class="relative w-full sm:w-64 lg:w-48">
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
					onclick={() => show({ status: null })}
				>
					{t.dashboard.all} <span class="tabular-nums">{monitors.items.length}</span>
				</Button>
				{#each statuses.filter((s) => counts[s] || status === s) as s (s)}
					{const Icon = statusLook[s].icon}
					<Button
						size="sm"
						variant={status === s ? 'secondary' : 'ghost'}
						aria-pressed={status === s}
						onclick={() => show({ status: status === s ? null : s })}
					>
						<Icon class={statusLook[s].cls} aria-hidden="true" />
						{t.status[s]} <span class="tabular-nums">{counts[s]?.length ?? 0}</span>
					</Button>
				{/each}
			</div>
			{#if types.length > 1 || type}
				<NativeSelect.Root
					size="sm"
					aria-label={t.dashboard.typeFilter}
					class={type ? active : ''}
					bind:value={() => type ?? '', (v) => show({ type: v || null })}
				>
					<NativeSelect.Option value="">{t.dashboard.allTypes}</NativeSelect.Option>
					{#each types as x (x)}
						<NativeSelect.Option value={x}>
							{t.typeShort[x]} ({byType[x]?.length ?? 0})
						</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			{/if}
			{#if tags.length}
				<NativeSelect.Root
					size="sm"
					aria-label={t.dashboard.tagFilter}
					class="max-w-28 {tag ? active : ''}"
					bind:value={() => tag ?? '', (v) => (tag = v || null)}
				>
					<NativeSelect.Option value="">{t.dashboard.allTags}</NativeSelect.Option>
					{#each tags as tg (tg)}
						<NativeSelect.Option value={tg}>#{tg}</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			{/if}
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
		</div>
		<div class="-my-1 flex min-h-8 flex-wrap items-center gap-x-2">
			<p class="text-sm text-muted-foreground tabular-nums" aria-live="polite">
				{t.dashboard.summary(visible.length, monitors.items.length)}
			</p>
			{#if filtered && visible.length}
				<Button size="sm" variant="ghost" onclick={clear}><X />{t.dashboard.clearFilters}</Button>
			{/if}
		</div>

		{#if visible.length === 0}
			<div class="panel px-4 py-16 text-center">
				<p class="mb-3 text-muted-foreground">{t.dashboard.noMatch}</p>
				<Button variant="outline" onclick={clear}>{t.dashboard.clearFilters}</Button>
			</div>
		{:else}
			<div
				bind:this={table}
				role="table"
				aria-label={t.home.title}
				class="divide-y overflow-hidden panel"
			>
				<!-- Phones only have "Select all shown" here, no column headers. -->
				<div role="row" class="flex min-h-11 items-center text-sm {columns}">
					<div role="columnheader" class="relative">
						<label class="flex min-h-11 cursor-pointer items-center">
							<span class="flex w-11 shrink-0 justify-center">
								<Checkbox
									bind:ref={selectAll}
									bind:checked={
										() => allPicked, (on: boolean) => (ticked = on ? visible.map((m) => m.id) : [])
									}
									bind:indeterminate={() => picked.length > 0 && !allPicked, () => {}}
								/>
							</span>
							<span class="pl-1 lg:sr-only">{t.bulk.selectAll(visible.length)}</span>
						</label>
					</div>
					{@render header('name')}
					{@render header('status')}
					{@render plain(t.dashboard.columns.type)}
					{@render header('response')}
					{@render header('uptime')}
					{@render plain(t.dashboard.columns.recent)}
					<div role="columnheader" class="relative max-lg:hidden">
						<span class="sr-only">{t.dashboard.columns.actions}</span>
					</div>
				</div>
				{#each visible as m (m.id)}
					<MonitorRow
						{m}
						cause={causes.of(m)}
						selected={ticked.includes(m.id)}
						onselect={(on) => (ticked = on ? [...ticked, m.id] : ticked.filter((x) => x !== m.id))}
						ontoggle={() => toggle(m.id, m.name, m.status === 'paused')}
						ondelete={() => {
							deleting = { id: m.id, name: m.name };
							deleteOpen = true;
						}}
					/>
				{/each}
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
