<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import Clock from '@lucide/svelte/icons/clock';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { api } from '#lib/api/client.js';
	import { causeText } from '#lib/causes.svelte.js';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import { appendPage, durationParts, mergeIncidents, type Incident } from '#lib/incidents.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { shortTime } from '#lib/short-time.js';
	import { locale, t } from '#lib/strings.js';

	const L = t.incidents;
	const HOUR = 3_600_000;
	const ranges = { '24h': 24 * HOUR, '7d': 7 * 24 * HOUR, '30d': 30 * 24 * HOUR, all: null };
	type Range = keyof typeof ranges;
	type State = keyof typeof L.states;
	const states = Object.keys(L.states) as State[];
	const rangeNames = Object.keys(ranges) as Range[];

	// The filters live in the URL. A value it cannot have counts as not set.
	const query = $derived(page.url.searchParams);
	const monitorId = $derived(
		/^[1-9]\d{0,14}$/.test(query.get('monitorId') ?? '') ? Number(query.get('monitorId')) : null
	);
	const show = $derived(states.find((s) => s === query.get('state')) ?? 'all');
	const range = $derived(rangeNames.find((r) => r === query.get('range')) ?? 'all');

	function setFilter(name: 'monitorId' | 'state' | 'range', value: string) {
		const others = [...query].filter(([k]) => k !== name);
		const next = new URLSearchParams(value === 'all' ? others : [...others, [name, value]]);
		void goto(resolve(`/incidents?${next}`), { replace: true, reset: false });
	}

	let items = $state.raw<Incident[]>([]);
	let nextCursor = $state<string | null>(null);
	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let more = $state<'idle' | 'loading' | 'failed'>('idle');
	let from: string | undefined; // fixed when a filter is chosen, so that every page agrees
	let list = 0; // changes with the filters; an answer for an older list is dropped

	type Params = { monitorId?: number; limit?: number; cursor?: string; from?: string; to?: string };
	async function get(params: Params, all = false) {
		const { data } = await api
			.GET('/incidents', {
				params: {
					query: {
						monitorId: monitorId ?? undefined,
						ongoing: all || show === 'all' ? undefined : show === 'ongoing',
						from,
						...params
					}
				}
			})
			.catch(() => ({ data: undefined }));
		const now = Date.now();
		return (
			data && {
				items: data.items.map((i) => ({ ...i, since: now - i.durationSeconds * 1000 })),
				nextCursor: data.nextCursor
			}
		);
	}

	let loading: Promise<void> | undefined;
	async function loadFirst() {
		const mine = ++list;
		const length = ranges[range];
		from = length ? new Date(Date.now() - length).toISOString() : undefined;
		phase = 'loading';
		more = 'idle';
		const first = await get({});
		if (mine !== list) return;
		phase = first ? 'ready' : 'failed';
		items = first?.items ?? [];
		nextCursor = first?.nextCursor ?? null;
	}
	$effect(() => {
		void [monitorId, show, range];
		loading = untrack(loadFirst);
	});

	// Its rows went away one by one, but there are more pages.
	$effect(() => {
		if (phase === 'ready' && items.length === 0 && nextCursor) loading = untrack(loadFirst);
	});

	let count = $state<HTMLElement>();
	let moreButton = $state<HTMLElement | null>(null);
	async function loadMore() {
		if (!nextCursor || more === 'loading') return;
		const mine = list;
		more = 'loading';
		const next = await get({ cursor: nextCursor });
		if (mine !== list) return;
		more = next ? 'idle' : 'failed';
		if (!next) return;
		items = appendPage(items, next.items);
		const focused = document.activeElement === moreButton;
		nextCursor = next.nextCursor;
		if (nextCursor || !focused) return;
		await tick(); // the button is gone, and its focus with it
		count?.focus();
	}

	// Live: a monitor that changed status started or ended an incident, so read its latest ones.
	// One at a time, so that an older answer cannot replace a newer one.
	const MANY = 5;
	const waiting = (i: Incident) => !!i.notified?.some((n) => n.outcome === 'pending');
	let queue = Promise.resolve();
	let queued = 0;
	function refresh(ids?: number[]) {
		const mine = list;
		const wanted = monitorId ? ids?.filter((id) => id === monitorId) : ids;
		const reads =
			!wanted || wanted.length > MANY
				? [{ limit: 200 }]
				: wanted.map((id) => ({ monitorId: id, limit: 20 }));
		const seen: number[] = [];
		const read = async (params: Params, only?: number) => {
			const fresh = mine === list ? await get(params, true) : undefined;
			if (mine !== list || !fresh || phase !== 'ready') return;
			const found = fresh.items.filter((i) => !only || i.id === only);
			seen.push(...found.map((i) => i.id));
			items = mergeIncidents(
				items,
				found,
				(i) => show === 'all' || i.ongoing === (show === 'ongoing'),
				nextCursor !== null
			);
		};
		queued++;
		queue = queue
			.then(async () => {
				await loading;
				for (const params of reads) await read(params);
				// Listed ones that can still change, but are older than what was just read.
				for (const i of items) {
					if (seen.includes(i.id) || !(i.ongoing || waiting(i))) continue;
					if (wanted && !wanted.includes(i.monitor.id)) continue;
					const to = new Date(Date.parse(i.startedAt) + 1).toISOString(); // exclusive
					// Without from: it may have started before the range.
					await read({ monitorId: i.monitor.id, from: undefined, to, limit: 20 }, i.id);
				}
			})
			.finally(() => queued--);
	}

	$effect(() => monitors.use());
	const statuses = $derived(monitors.items.map((m) => `${m.id}:${m.status}`).join());
	let known: Map<number, string> | null = null;
	$effect(() => {
		void statuses; // not on every beat
		if (!monitors.loaded) return;
		untrack(() => {
			const now = new Map(monitors.items.map((m) => [m.id, m.status as string]));
			const before = known;
			known = now;
			if (!before) return;
			items = items.filter((i) => now.has(i.monitor.id) || !before.has(i.monitor.id)); // deleted
			refresh([...now.keys()].filter((id) => before.get(id) !== now.get(id)));
		});
	});

	// Events are not replayed, so read again after every (re)connect.
	$effect(() => {
		if (monitors.connected) untrack(() => refresh());
	});

	// No event says that an alert was sent, so ask while one is waiting. Ask too when an ongoing
	// incident does not fit its monitor's status, because a read above failed.
	$effect(() => {
		const timer = setInterval(() => {
			if (queued) return;
			const stale = items.filter((i) => {
				const status = i.ongoing && known?.get(i.monitor.id);
				return waiting(i) || (status && status !== 'down');
			});
			if (stale.length) refresh([...new Set(stale.map((i) => i.monitor.id))]);
		}, 5000);
		return () => clearInterval(timer);
	});

	// One clock for the page. The relative times need it less often than the ongoing durations.
	let now = $state(Date.now());
	$effect(() => {
		const timer = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(timer);
	});
	const slowNow = $derived(Math.floor(now / 10_000) * 10_000);
	const ago = (time: string) => {
		const s = shortTime(time, slowNow);
		return !s ? '' : s.unit === 'now' ? L.ago.now : L.ago.past(t.ago[s.unit](s.n));
	};
	const lasted = (i: Incident) =>
		L.duration(durationParts(i.ongoing ? (now - i.since) / 1000 : i.durationSeconds));

	const shortFormat = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' });
	const fullFormat = new Intl.DateTimeFormat(locale, { dateStyle: 'full', timeStyle: 'medium' });
	const short = (time: string) => shortFormat.format(new Date(time));
	const full = (time: string) => fullFormat.format(new Date(time));

	const outcomeLook = {
		sent: { icon: CircleCheck, cls: 'text-muted-foreground' },
		failed: { icon: TriangleAlert, cls: 'text-status-pending' },
		pending: { icon: Clock, cls: 'text-muted-foreground' }
	};

	let open = $state<number[]>([]);
	const toggle = (id: number) =>
		(open = open.includes(id) ? open.filter((x) => x !== id) : [...open, id]);

	const options = $derived(
		monitors.items.toSorted((a, b) => a.name.localeCompare(b.name, locale, { numeric: true }))
	);
</script>

<main class="page">
	<PageHeader title={L.title} subtitle={L.subtitle}>
		{#if monitors.loaded && !monitors.connected}
			<p role="status" class="text-sm text-muted-foreground">{t.home.reconnecting}</p>
		{/if}
	</PageHeader>

	<div class="flex flex-wrap items-center gap-2">
		<NativeSelect.Root
			size="sm"
			class="w-full sm:w-56"
			aria-label={L.monitorFilter}
			bind:value={() => String(monitorId ?? 'all'), (v) => setFilter('monitorId', v)}
		>
			<NativeSelect.Option value="all">{L.allMonitors}</NativeSelect.Option>
			{#if monitorId && !options.some((m) => m.id === monitorId)}
				<NativeSelect.Option value={String(monitorId)}>#{monitorId}</NativeSelect.Option>
			{/if}
			{#each options as m (m.id)}
				<NativeSelect.Option value={String(m.id)}>{m.name}</NativeSelect.Option>
			{/each}
		</NativeSelect.Root>
		<NativeSelect.Root
			size="sm"
			aria-label={t.detail.rangeLabel}
			bind:value={() => range, (v) => setFilter('range', v)}
		>
			{#each rangeNames as r (r)}
				<NativeSelect.Option value={r}>{L.ranges[r]}</NativeSelect.Option>
			{/each}
		</NativeSelect.Root>
		<div class="flex gap-1" role="group" aria-label={L.stateFilter}>
			{#each states as s (s)}
				<Button
					size="sm"
					variant={show === s ? 'secondary' : 'ghost'}
					aria-pressed={show === s}
					onclick={() => setFilter('state', s)}
				>
					{L.states[s]}
				</Button>
			{/each}
		</div>
	</div>

	{#if phase === 'failed'}
		<div class="panel">
			<LoadFailed
				text={L.loadFailed}
				detail={t.errors.pageFailedBody}
				onretry={() => (loading = loadFirst())}
			/>
		</div>
	{:else if phase === 'loading'}
		<div class="divide-y overflow-hidden panel" aria-busy="true" aria-label={L.loading}>
			{#each { length: 6 }, i (i)}
				<div class="flex items-center gap-4 px-4 py-4 sm:px-4.5">
					<Skeleton class="h-6 w-24" /><Skeleton class="h-4 flex-1" /><Skeleton class="h-4 w-16" />
				</div>
			{/each}
		</div>
	{:else if items.length === 0 && !nextCursor}
		<div class="panel px-4 py-16 text-center">
			{#if monitorId || show !== 'all'}
				<p class="mb-3 text-muted-foreground">{L.emptyFiltered}</p>
				<Button variant="outline" href={resolve('/incidents')}>{t.dashboard.clearFilters}</Button>
			{:else}
				<p class="font-medium">{L.empty}</p>
				<p class="mt-1 text-muted-foreground">{L.emptyBody}</p>
			{/if}
		</div>
	{:else}
		<div class="overflow-hidden panel text-sm">
			<div class="incident head border-b py-2 text-xs text-muted-foreground" aria-hidden="true">
				<span class="state">{L.status}</span>
				<span class="what">{L.what}</span>
				<span class="start">{L.started}</span>
				<span class="lasted">{L.lasted}</span>
				<span class="told">{L.notified}</span>
			</div>
			<ul class="divide-y">
				{#each items as i (i.id)}
					{const expanded = $derived(open.includes(i.id))}
					<li class="incident py-3 {i.ongoing ? 'row-down' : ''}" data-incident={i.id}>
						<div class="state">
							{#if i.ongoing}
								<StatusBadge status="down" text={L.states.ongoing} />
							{:else if i.endReason === 'recovered'}
								<StatusBadge status="resolved" />
							{:else}
								<StatusBadge status="ended" />
								{#if i.endReason}
									<span class="inline-block align-middle text-xs text-muted-foreground">
										({L.endReasons[i.endReason]})
									</span>
								{/if}
							{/if}
						</div>
						<div class="what min-w-0">
							<a
								href={resolve('/monitors/[id]', { id: String(i.monitor.id) })}
								class="font-medium wrap-anywhere hover:underline"
							>
								{i.monitor.name}
							</a>
							<p
								id="cause-{i.id}"
								class="wrap-anywhere text-muted-foreground {expanded ? '' : 'line-clamp-2'}"
								title={i.cause ? causeText(i.cause) : undefined}
							>
								{i.cause ? causeText(i.cause) : t.overview.noReason}
							</p>
						</div>
						<div class="start">
							<span class="text-muted-foreground lg:sr-only">{L.started}</span>
							<time datetime={i.startedAt} title={full(i.startedAt)} class="tabular-nums">
								{expanded ? full(i.startedAt) : short(i.startedAt)}
								<span class="text-muted-foreground lg:block">{ago(i.startedAt)}</span>
							</time>
							{#if expanded && i.endedAt}
								<p class="mt-1">
									<span class="text-muted-foreground">{L.ended}</span>
									<time datetime={i.endedAt} class="tabular-nums">{full(i.endedAt)}</time>
								</p>
							{/if}
						</div>
						<div class="lasted font-medium whitespace-nowrap tabular-nums">
							<span class="sr-only">{L.lasted}</span>
							{lasted(i)}
						</div>
						<div class="told flex min-w-0 flex-wrap items-center gap-1.5 lg:block">
							<span class="text-muted-foreground lg:sr-only">{L.notified}</span>
							{#if !i.notified}
								<span class="text-muted-foreground" title={L.notRecordedHint}>{L.notRecorded}</span>
							{:else if i.notified.length === 0}
								<StatusBadge status="warning" text={t.monitor.alerts.none} />
							{:else}
								<ul class="flex flex-wrap gap-1">
									{#each i.notified as n (n.id)}
										{const look = $derived(outcomeLook[n.outcome])}
										<li
											class="inline-flex max-w-full items-center gap-1 rounded-md border bg-card px-1.5 py-0.5 text-xs"
											title="{n.name} ({t.notify.types[n.type]}): {L.outcomes[n.outcome]}"
										>
											<look.icon class="size-3.5 shrink-0 {look.cls}" aria-hidden="true" />
											<span class="truncate">{n.name}</span>
											<span class="shrink-0 {look.cls}">{L.outcomes[n.outcome]}</span>
										</li>
									{/each}
								</ul>
							{/if}
						</div>
						<Button
							variant="ghost"
							size="icon-sm"
							class="toggle"
							aria-expanded={expanded}
							aria-controls="cause-{i.id}"
							aria-label={L.details(i.monitor.name)}
							onclick={() => toggle(i.id)}
						>
							<ChevronDown class="transition-transform {expanded ? 'rotate-180' : ''}" />
						</Button>
					</li>
				{/each}
			</ul>
		</div>
	{/if}

	<div class="flex flex-wrap items-center justify-center gap-3 text-sm text-muted-foreground">
		<!-- Always here, so that screen readers announce each change. -->
		<p role="status" tabindex="-1" bind:this={count}>
			{#if phase === 'ready' && items.length > 0}
				{L.showing(items.length)}{nextCursor ? '' : ` · ${L.end}`}
			{/if}
		</p>
		{#if phase === 'ready' && nextCursor}
			{#if more === 'failed'}
				<p role="alert" class="text-foreground">{L.moreFailed}</p>
			{/if}
			<Button
				bind:ref={moreButton}
				variant="outline"
				onclick={loadMore}
				aria-disabled={more === 'loading'}
				class="aria-disabled:opacity-50"
			>
				{more === 'loading'
					? L.loadingMore
					: more === 'failed'
						? t.containers.retry
						: t.detail.more}
			</Button>
		{/if}
	</div>
</main>

<style>
	/* A card on small screens, a table row on large ones. */
	.incident {
		display: grid;
		grid-template-areas: 'state lasted toggle' 'what what what' 'start start start' 'told told told';
		grid-template-columns: minmax(0, 1fr) auto auto;
		gap: 0.375rem 0.5rem;
		align-items: center;
		padding-inline: 1rem;
	}
	.head {
		display: none;
	}
	.state {
		grid-area: state;
	}
	.what {
		grid-area: what;
	}
	.start {
		grid-area: start;
	}
	.lasted {
		grid-area: lasted;
	}
	.told {
		grid-area: told;
	}
	.incident :global(.toggle) {
		grid-area: toggle;
	}
	@media (width >= 64rem) {
		.incident {
			display: grid;
			grid-template-areas: 'state what start lasted told toggle';
			grid-template-columns: 7rem minmax(0, 1fr) 9.5rem 6.5rem 12.5rem 2rem;
			gap: 0 0.75rem;
			align-items: start;
			padding-inline: 1.125rem;
		}
		.incident :global(.toggle) {
			margin-top: -0.25rem;
		}
	}
</style>
