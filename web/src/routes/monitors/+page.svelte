<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { MediaQuery } from 'svelte/reactivity';
	import { afterNavigate, beforeNavigate, goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ArrowUpDown from '@lucide/svelte/icons/arrow-up-down';
	import Pin from '@lucide/svelte/icons/pin';
	import Plus from '@lucide/svelte/icons/plus';
	import Search from '@lucide/svelte/icons/search';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import X from '@lucide/svelte/icons/x';
	import { Causes } from '#lib/causes.svelte.js';
	import BulkBar from '#lib/components/bulk-bar.svelte';
	import DeleteMonitorDialog from '#lib/components/delete-monitor-dialog.svelte';
	import EndMaintenanceDialog from '#lib/components/end-maintenance-dialog.svelte';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import MonitorRow, { columns } from '#lib/components/monitor-row.svelte';
	import StartMaintenanceDialog from '#lib/components/start-maintenance-dialog.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import {
		alertsNobody,
		filterMonitors,
		hasStatus,
		inOrder,
		nextSort,
		noFilters,
		pickedMonitors,
		shownStatus,
		sortMonitors,
		statuses,
		tickedAfterAction,
		tickedAfterFilter,
		viewFromUrl,
		viewToUrl,
		type SortKey,
		type View
	} from '#lib/monitor-list.js';
	import { deleteMonitor, monitors, setPaused, setPinned } from '#lib/monitors.svelte.js';
	import { statusLook } from '#lib/status-look.js';
	import { locale, t } from '#lib/strings.js';

	let deleting = $state<{ id: number; name: string } | null>(null);
	let deleteOpen = $state(false);
	let starting = $state.raw<{ id: number; name: string }[]>([]);
	let startOpen = $state(false);
	let ending = $state.raw<{ windowId: number; name: string } | null>(null);
	let endOpen = $state(false);
	const wide = new MediaQuery('min-width: 64rem'); // Tailwind's lg: a table, not cards

	// The filters and the sort order. They are also in the URL, so Back and a reload keep them.
	let view = $state.raw(viewFromUrl(page.url.searchParams));
	const { q, status, type, tag, notAlerting, pinned, sort } = $derived(view);
	// A link to this page, or Back, while it is open. 'goto' is our own change below.
	afterNavigate((nav) => {
		if (nav.type !== 'goto') setView(viewFromUrl(page.url.searchParams));
	});
	// Leaving while a typed search is not in the URL yet: writing it now would come back here.
	beforeNavigate((nav) => {
		if (nav.type !== 'goto') stopTyping();
	});
	let typing: ReturnType<typeof setTimeout> | undefined;
	function stopTyping() {
		clearTimeout(typing);
		typing = undefined;
	}
	function setView(next: View) {
		view = next;
		held = null; // a change that was asked for shows at once
		void tick().then(hold);
	}
	function show(change: Partial<View>, delay = 0) {
		setView({ ...view, ...change });
		stopTyping();
		if (delay) typing = setTimeout(writeUrl, delay);
		else writeUrl();
	}
	function writeUrl() {
		stopTyping();
		void goto(resolve(`/monitors${viewToUrl(page.url.search, view)}`), {
			replace: true,
			reset: false
		});
	}

	// A selected filter stays visible even when nothing matches it any more.
	const byTag = $derived(
		Object.groupBy(
			monitors.items.flatMap((m) => [...new Set(m.tags)]),
			(x) => x
		)
	);
	const tags = $derived([...new Set([...Object.keys(byTag), ...(tag ? [tag] : [])])].sort());
	const counts = $derived(
		Object.fromEntries(
			statuses.map((s) => [s, monitors.items.filter((m) => hasStatus(m, s)).length])
		)
	);
	const byType = $derived(Object.groupBy(monitors.items, (m) => m.type));
	const types = $derived(
		(Object.keys(t.typeShort) as (keyof typeof t.typeShort)[]).filter(
			(x) => byType[x] || type === x
		)
	);
	const pinnedCount = $derived(monitors.items.filter((m) => m.pinned).length);
	const notAlertingCount = $derived(monitors.items.filter(alertsNobody).length);
	const shownStatuses = $derived(monitors.items.map((m) => `${m.id}:${shownStatus(m)}`).join());
	const sorted = $derived.by(() => {
		void shownStatuses;
		return sortMonitors(
			filterMonitors(monitors.items, { q, status, type, tag, notAlerting, pinned }),
			sort,
			locale
		);
	});
	// While someone is in the list, live updates change the rows but not which ones are shown or
	// where, so that a click cannot land on another monitor. The ids it holds, or null.
	let held = $state.raw<number[] | null>(null);
	const visible = $derived(held ? inOrder(monitors.items, held) : sorted);
	let rows = $state<HTMLElement | null>(null);
	let pointerUntil = 0; // on a touch screen the pointer leaves just before the click
	let release: ReturnType<typeof setInterval> | undefined;
	const inList = () =>
		!!rows &&
		(performance.now() < pointerUntil ||
			!!rows.querySelector(':focus-visible, [aria-haspopup="menu"][aria-expanded="true"]'));
	function hold() {
		if (held || !inList()) return;
		held = visible.map((m) => m.id);
		clearInterval(release);
		release = setInterval(() => {
			if (inList()) return;
			clearInterval(release);
			held = null;
		}, 300);
	}
	$effect(() => {
		if (!rows) pointerUntil = 0;
	});
	$effect(() => () => {
		clearInterval(release);
		stopTyping();
	});
	let ticked = $state<number[]>([]);
	const picked = $derived(pickedMonitors(visible, ticked));
	const allPicked = $derived(picked.length > 0 && picked.length === visible.length);
	let selectAll = $state<HTMLElement | null>(null);
	$effect(() => {
		void [q, status, type, tag, notAlerting, pinned];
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
	const filtered = $derived(!!(q.trim() || status || type || tag || notAlerting || pinned));

	let actionError = $state('');
	async function toggle(id: number, name: string, paused: boolean) {
		actionError = '';
		if (!(await setPaused(id, !paused))) actionError = t.monitor.updateFailed(name);
	}

	async function togglePin(id: number, name: string, pin: boolean) {
		actionError = '';
		if (!(await setPinned(id, pin))) actionError = t.monitor.pinFailed(name);
	}

	// The button that was clicked goes away, so the focus moves to the search field.
	let search = $state<HTMLElement | null>(null);
	function clear() {
		show({ ...noFilters, sort: null });
		search?.focus();
	}

	// A new order can move the row that has the focus, and the browser drops the focus of an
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
	{const now = $derived(sort ?? { key: 'status', dir: 'asc' })}
	{const dir = $derived(now.key === key ? now.dir : undefined)}
	{const Icon = $derived(dir === 'asc' ? ArrowUp : dir === 'desc' ? ArrowDown : ArrowUpDown)}
	<div
		role="columnheader"
		aria-sort={dir === 'asc' ? 'ascending' : dir ? 'descending' : undefined}
		class="min-w-0"
	>
		<!-- The negative margin lines the text up with the cells below. -->
		<button
			type="button"
			class="-mx-1.5 flex min-h-8 items-center gap-1 rounded-md px-1.5 text-left text-[0.8125rem] leading-tight outline-none hover:bg-muted focus-visible:ring-3 focus-visible:ring-ring/50 {dir
				? 'bg-secondary font-semibold'
				: 'font-medium text-muted-foreground'}"
			onclick={() => show({ sort: nextSort(sort, key) })}
		>
			<span class="max-xl:w-min">{t.dashboard.columns[key]}</span>
			<Icon class="size-3.5 shrink-0" aria-hidden="true" />
		</button>
	</div>
{/snippet}

{#snippet plain(text: string)}
	<div
		role="columnheader"
		class="min-w-0 text-[0.8125rem] leading-tight font-medium text-muted-foreground"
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
			<div class="relative w-full sm:w-64 lg:w-56">
				<Search
					class="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
					aria-hidden="true"
				/>
				<Input
					type="search"
					bind:ref={search}
					bind:value={() => q, (v: string) => show({ q: v }, 300)}
					onchange={() => typing && writeUrl()}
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
						{t.status[s]} <span class="tabular-nums">{counts[s]}</span>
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
			{#if tags.length > 6}
				<NativeSelect.Root
					size="sm"
					aria-label={t.dashboard.tagFilter}
					class="max-w-40 {tag ? active : ''}"
					bind:value={() => tag ?? '', (v) => show({ tag: v || null })}
				>
					<NativeSelect.Option value="">{t.dashboard.allTags}</NativeSelect.Option>
					{#each tags as tg (tg)}
						<NativeSelect.Option value={tg}>#{tg} ({byTag[tg]?.length ?? 0})</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			{:else if tags.length}
				<div
					class="flex max-w-full flex-wrap gap-1"
					role="group"
					aria-label={t.dashboard.tagFilter}
				>
					{#each tags as tg (tg)}
						<Button
							size="sm"
							variant={tag === tg ? 'secondary' : 'outline'}
							aria-pressed={tag === tg}
							title={tg}
							onclick={() => show({ tag: tag === tg ? null : tg })}
						>
							<span class="max-w-40 truncate">#{tg}</span>
							<span class="tabular-nums">{byTag[tg]?.length ?? 0}</span>
						</Button>
					{/each}
				</div>
			{/if}
			{#if pinnedCount || pinned}
				<Button
					size="sm"
					variant={pinned ? 'secondary' : 'ghost'}
					aria-pressed={pinned}
					onclick={() => show({ pinned: !pinned })}
				>
					<Pin class="text-muted-foreground" aria-hidden="true" />
					{t.monitor.pinned} <span class="tabular-nums">{pinnedCount}</span>
				</Button>
			{/if}
			{#if notAlertingCount || notAlerting}
				<Button
					size="sm"
					variant={notAlerting ? 'secondary' : 'ghost'}
					aria-pressed={notAlerting}
					onclick={() => show({ notAlerting: !notAlerting })}
				>
					<TriangleAlert class="text-status-pending" aria-hidden="true" />
					{t.dashboard.notAlerting} <span class="tabular-nums">{notAlertingCount}</span>
				</Button>
			{/if}
			{#if !wide.current}
				<label class="flex max-w-full items-center gap-2 text-sm text-muted-foreground">
					<span class="shrink-0">{t.dashboard.sortBy}</span>
					<NativeSelect.Root
						size="sm"
						class="min-w-0 text-foreground {sort ? active : ''}"
						bind:value={
							() => `${sort?.key ?? 'status'} ${sort?.dir ?? 'asc'}`,
							(v: string) => {
								const [key, dir] = v.split(' ');
								show({ sort: viewFromUrl(new URLSearchParams({ sort: key, dir })).sort });
							}
						}
					>
						{#each Object.entries(t.dashboard.sortOptions) as [key, { asc, desc }] (key)}
							<NativeSelect.Option value="{key} asc">{asc}</NativeSelect.Option>
							<NativeSelect.Option value="{key} desc">{desc}</NativeSelect.Option>
						{/each}
					</NativeSelect.Root>
				</label>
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
				role={wide.current ? 'table' : undefined}
				aria-label={wide.current ? t.home.title : undefined}
				class="divide-y overflow-hidden panel"
			>
				<!-- Without the columns this is only "Select all shown". -->
				<div
					role={wide.current ? 'row' : undefined}
					class="flex min-h-11 items-center text-sm {columns}"
				>
					<div role={wide.current ? 'columnheader' : undefined} class="relative">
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
					{#if wide.current}
						{@render header('name')}
						{@render header('status')}
						{@render plain(t.dashboard.columns.type)}
						{@render header('response')}
						{@render header('uptime')}
						{@render plain(t.dashboard.columns.recent)}
						<div role="columnheader" class="relative">
							<span class="sr-only">{t.dashboard.columns.actions}</span>
						</div>
					{/if}
				</div>
				<div
					bind:this={rows}
					role={wide.current ? 'rowgroup' : 'list'}
					aria-label={wide.current ? undefined : t.home.title}
					class="divide-y"
					onpointerenter={() => {
						pointerUntil = Infinity;
						hold();
					}}
					onpointerleave={() => (pointerUntil = performance.now() + 300)}
					onfocusin={hold}
				>
					{#each visible as m (m.id)}
						<MonitorRow
							{m}
							cause={causes.of(m)}
							wide={wide.current}
							selected={ticked.includes(m.id)}
							onselect={(on) =>
								(ticked = on ? [...ticked, m.id] : ticked.filter((x) => x !== m.id))}
							ontoggle={() => toggle(m.id, m.name, m.status === 'paused')}
							onpin={() => togglePin(m.id, m.name, !m.pinned)}
							onmaintenance={() => {
								if (m.maintenance?.active) {
									ending = m.maintenance;
									endOpen = true;
								} else {
									starting = [{ id: m.id, name: m.name }];
									startOpen = true;
								}
							}}
							ondelete={() => {
								deleting = { id: m.id, name: m.name };
								deleteOpen = true;
							}}
						/>
					{/each}
				</div>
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
<StartMaintenanceDialog bind:open={startOpen} targets={starting} />
{#if ending}
	<EndMaintenanceDialog bind:open={endOpen} windowId={ending.windowId} name={ending.name} />
{/if}
