<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import CircleX from '@lucide/svelte/icons/circle-x';
	import Plus from '@lucide/svelte/icons/plus';
	import SearchIcon from '@lucide/svelte/icons/search';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import X from '@lucide/svelte/icons/x';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Command from '#lib/components/ui/command/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { containerKind } from '#lib/containers.js';
	import { inOrder, isProblem, searchFields, shownStatus, statuses } from '#lib/monitor-list.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { navGroups } from '#lib/nav.js';
	import { isMac, search } from '#lib/search-box.svelte.js';
	import { searchItems } from '#lib/search.js';
	import { statusLook } from '#lib/status-look.js';
	import { t } from '#lib/strings.js';

	const S = t.search;
	const MAX = 8; // rows in a group
	const uid = $props.id();

	const pages = [
		...navGroups.flatMap((g) => g.links).map((l) => ({ ...l, words: [l.under ?? ''] })),
		{ href: resolve('/monitors/new'), label: t.monitor.add, icon: Plus, words: ['add new'] },
		{
			href: resolve('/monitors?status=down'),
			label: S.down,
			icon: CircleX,
			words: ['down', t.status.down]
		}
	];

	let q = $state('');
	let containers = $state.raw<components['schemas']['Container'][]>([]);
	let loading = $state(false);
	let containersReady = $state(false);
	let containersFailed = $state(false);
	let fetchedAt = -Infinity;
	const FRESH_MS = 30_000;

	// 503: Docker is not connected, so there is no group and nothing to say. Any other failure is
	// shown, and tried again when the search is next opened.
	async function loadContainers() {
		if (loading || Date.now() - fetchedAt < FRESH_MS) return;
		loading = true;
		const signal = AbortSignal.timeout(10_000);
		const res = await api.GET('/containers', { signal }).catch(() => null);
		containers = res?.data?.items ?? [];
		containersReady = !!res?.data || res?.response.status === 503;
		containersFailed = !containersReady;
		if (containersReady) fetchedAt = Date.now();
		loading = false;
	}
	$effect.pre(() => {
		if (!search.open) return;
		untrack(() => {
			q = '';
			void loadContainers();
		});
	});

	const text = $derived(q.trim());
	// Only opening it, a new search or a first load changes the rows, not a live update: a row must
	// not move away from the pointer or the selection. Its status stays live, see matches.
	const found = $derived.by(() => {
		void [search.open, monitors.loaded, containersReady];
		const query = text;
		return untrack(() => {
			const items = query ? monitors.items : monitors.items.filter(isProblem);
			return {
				monitors: searchItems(items, query, (m) => ({
					name: m.name,
					others: searchFields(m),
					problem: statuses.indexOf(shownStatus(m)) * 2 + (m.pinned ? 0 : 1)
				})).map((m) => m.id),
				containers: query
					? searchItems(containers, query, (c) => ({
							name: c.name,
							others: [c.project, c.image],
							problem: ['pending', 'up', 'paused'].indexOf(containerKind(c))
						})).map((c) => c.name)
					: [],
				pages: searchItems(pages, query, (p) => ({ name: p.label, others: p.words }))
			};
		});
	});
	// Without those deleted since.
	const matches = $derived(inOrder(monitors.items, found.monitors));
	const rows = $derived(matches.slice(0, MAX));
	const dockerRows = $derived(
		found.containers.flatMap((name) => containers.find((c) => c.name === name) ?? [])
	);
	const count = $derived(matches.length + dockerRows.length + found.pages.length);
	const waiting = $derived(loading || (!monitors.loaded && !monitors.failed));

	const summary = $derived(
		[
			waiting && !count ? t.home.loading : text ? S.results(count) : '',
			text && containersFailed ? S.containersFailed : ''
		]
			.filter(Boolean)
			.join('. ')
	);
	// Read out once the typing stops.
	let announced = $state('');
	$effect(() => {
		if (!search.open) {
			announced = '';
			return;
		}
		const next = summary;
		const timer = setTimeout(() => (announced = next), 300);
		return () => clearTimeout(timer);
	});

	const typing = (el: EventTarget | null) =>
		el instanceof HTMLElement &&
		(el.isContentEditable ||
			el.matches('textarea, select, input:not([type=checkbox], [type=radio], [type=button])'));

	function onkeydown(e: KeyboardEvent) {
		if (e.isComposing || e.altKey) return;
		if (!e.key) return; // autofill
		// On a Thai keyboard the K key gives another letter, so go by its place there.
		const k = e.key.toLowerCase() === 'k' || (e.code === 'KeyK' && !/^[a-z]$/i.test(e.key));
		const shortcut =
			k && !e.shiftKey && (isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey);
		const slash = e.key === '/' && !e.metaKey && !e.ctrlKey && !typing(e.target);
		if (!shortcut && !slash) return;
		// Also when nothing opens, and while the keys are held: the browser may have its own Ctrl+K.
		if (shortcut) e.preventDefault();
		if (e.repeat) return;
		// Something else is open, such as a delete to confirm or a menu.
		if (
			!search.open &&
			document.querySelector('[role=dialog], [role=alertdialog], [role=menu], [role=listbox]')
		)
			return;
		e.preventDefault();
		search.open = shortcut ? !search.open : true;
	}
	const close = () => (search.open = false);
	$effect(() => close); // the session ended: do not open again after the next login

	// A click that opens a new tab leaves the search open, like a middle click.
	const followed = (e: MouseEvent) => {
		if (!e.metaKey && !e.ctrlKey && !e.shiftKey) close();
	};
	// Cmd+Enter does what Cmd+click does. bits-ui would open the row in this tab.
	let list = $state<HTMLElement | null>(null);
	function newTab(e: KeyboardEvent) {
		if (e.key !== 'Enter' || !(e.metaKey || e.ctrlKey) || e.isComposing) return;
		e.preventDefault();
		e.stopPropagation();
		const row = list?.querySelector<HTMLAnchorElement>('a[data-selected]');
		if (row && !e.repeat) window.open(row.href, '_blank', 'noopener');
	}
</script>

<svelte:window {onkeydown} />

<!-- eslint-disable svelte/no-navigation-without-resolve -- the callers pass resolve()d hrefs -->
{#snippet more(href: string, label: string, Icon = ArrowRight)}
	<Command.LinkItem value="more:{href}" {href} onclick={followed}>
		<Icon class="size-4 text-muted-foreground" aria-hidden="true" />
		<span class="min-w-0 wrap-anywhere">{label}</span>
	</Command.LinkItem>
{/snippet}

{#snippet result(
	value: string,
	href: string,
	look: (typeof statusLook)['up'],
	name: string,
	detail: string,
	state: string
)}
	<Command.LinkItem {value} {href} onclick={followed}>
		<look.icon class="size-4 {look.cls}" aria-hidden="true" />
		<span class="grid min-w-0 flex-1">
			<span class="truncate" title={name}>{name}</span>
			<span class="truncate text-xs font-normal text-muted-foreground" title={detail}>
				{detail}
			</span>
		</span>
		<span class="shrink-0 text-xs font-medium {look.cls}">{state}</span>
	</Command.LinkItem>
{/snippet}

<Dialog.Root bind:open={search.open}>
	<!-- At the top, so that a phone's keyboard does not cover the field. -->
	<Dialog.Content
		showCloseButton={false}
		class="top-0 left-0 flex h-dvh max-w-none translate-x-0 translate-y-0 flex-col gap-0 rounded-none p-0 sm:top-[12dvh] sm:left-1/2 sm:h-auto sm:max-h-[76dvh] sm:max-w-xl sm:-translate-x-1/2 sm:rounded-xl"
	>
		<Dialog.Title class="sr-only">{S.open}</Dialog.Title>
		<Command.Root
			shouldFilter={false}
			vimBindings={false}
			disableInitialScroll
			label={S.placeholder}
			class="flex-1"
		>
			<div class="flex items-center gap-2 border-b pr-2 pl-4 focus-within:border-ring">
				<SearchIcon class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
				<Command.Input
					bind:value={q}
					placeholder={S.placeholder}
					aria-controls="{uid}-list"
					enterkeyhint="go"
					onkeydown={newTab}
				/>
				<!-- Command.Root takes Enter for the selected row. -->
				<Dialog.Close onkeydown={(e: KeyboardEvent) => e.key === 'Enter' && e.stopPropagation()}>
					{#snippet child({ props })}
						<Button
							{...props}
							variant="ghost"
							size="icon-sm"
							class="max-sm:size-11"
							aria-label={t.close}
						>
							<X />
						</Button>
					{/snippet}
				</Dialog.Close>
			</div>
			<p class="sr-only" role="status">
				{announced}
			</p>
			{#if monitors.old && monitors.loaded}
				<p class="px-4.5 pt-3 text-xs text-muted-foreground">{t.home.stale}</p>
			{/if}
			{#if !count && (waiting || !containersFailed)}
				<p class="px-4.5 pt-4 text-sm wrap-anywhere text-muted-foreground">
					{waiting ? t.home.loading : S.none(text)}
				</p>
			{/if}
			<!-- The space at the end lets the last rows scroll above a phone's keyboard. -->
			<Command.List
				bind:ref={list}
				id="{uid}-list"
				aria-label={S.list}
				class="min-h-0 flex-1 max-sm:pb-[45dvh]"
			>
				{#if rows.length}
					<Command.Group heading={text ? t.nav.monitors : t.overview.attention} value="monitors">
						{#each rows as m (m.id)}
							{@render result(
								`monitor:${m.id}`,
								resolve('/monitors/[id]', { id: String(m.id) }),
								statusLook[shownStatus(m)],
								m.name,
								[t.typeShort[m.type], m.target, ...m.tags].filter(Boolean).join(' · '),
								t.status[shownStatus(m)]
							)}
						{/each}
						{#if matches.length > MAX}
							{@render more(
								resolve(text ? `/monitors?q=${encodeURIComponent(text)}` : '/monitors'),
								text ? S.allMonitors(matches.length) : S.moreMonitors(MAX, matches.length)
							)}
						{/if}
					</Command.Group>
				{/if}
				{#if found.pages.length}
					<Command.Group heading={S.pages} value="pages">
						{#each found.pages as p (p.href)}
							<Command.LinkItem value="page:{p.href}" href={p.href} onclick={followed}>
								<p.icon class="size-4 text-muted-foreground" aria-hidden="true" />{p.label}
							</Command.LinkItem>
						{/each}
					</Command.Group>
				{/if}
				<!-- Last: they can arrive late, and must not move the rows above. -->
				{#if dockerRows.length || (text && containersFailed)}
					<Command.Group heading={t.nav.containers} value="containers">
						{#each dockerRows.slice(0, MAX) as c (c.name)}
							{@render result(
								`container:${c.name}`,
								resolve('/containers/[name]', { name: c.name }),
								statusLook[containerKind(c)],
								c.name,
								[c.project, c.image].filter(Boolean).join(' · '),
								`${t.containers.states[c.state] ?? c.state}${c.health ? ` · ${t.containers.health[c.health]}` : ''}`
							)}
						{/each}
						{#if dockerRows.length > MAX}
							{@render more(resolve('/containers'), S.moreContainers(MAX, dockerRows.length))}
						{/if}
						{#if containersFailed}
							<Command.LinkItem value="containers-failed" disabled class="cursor-default">
								<TriangleAlert class="size-4 text-status-pending" aria-hidden="true" />
								{S.containersFailed}
							</Command.LinkItem>
						{/if}
					</Command.Group>
				{/if}
				{#if !count && !waiting && text}
					{@render more(
						resolve(`/monitors?q=${encodeURIComponent(text)}`),
						S.inMonitors(text),
						SearchIcon
					)}
				{/if}
			</Command.List>
		</Command.Root>
	</Dialog.Content>
</Dialog.Root>
