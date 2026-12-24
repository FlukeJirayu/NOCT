<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { resolve } from '$app/paths';
	import { api, apiBase } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import {
		LOG_RANGES,
		logLevel,
		logsQuery,
		matchesLevel,
		MAX_TAIL,
		type LogRange
	} from '#lib/logs.js';
	import { locale, t } from '#lib/strings.js';

	type Line = components['schemas']['ContainerLogLine'] & { id: number; at: string };
	// The logs of all names, merged by time. With several, each line shows its container
	// in that container's colour.
	// editHref: the monitor whose containers these are, when there is one.
	let { names, editHref }: { names: string[]; editHref?: string } = $props();
	const L = t.containers;
	const MAX_LINES = 5000; // kept in memory; older lines are dropped
	// Compared by value: a parent that reloads its data passes an equal new array, which
	// must not reopen the stream.
	const key = $derived(names.join(','));
	const list = $derived(key.split(','));
	const merged = $derived(list.length > 1);

	// "shop-web-1" and "shop-db-1" are shown as "web-1" and "db-1".
	const labels = $derived.by(() => {
		const first = list[0];
		let cut = 0;
		for (let i = first.indexOf('-'); i > 0; i = first.indexOf('-', i + 1)) {
			const prefix = first.slice(0, i + 1);
			if (!list.every((n) => n.length > prefix.length && n.startsWith(prefix))) break;
			cut = i + 1;
		}
		// The golden angle keeps the hues of any number of containers apart.
		return new Map(list.map((n, i) => [n, { text: n.slice(cut), hue: (200 + i * 137.5) % 360 }]));
	});

	let lines = $state.raw<Line[]>([]);
	let trimmed = $state(false);
	let tail = $state('200');
	let range = $state<LogRange>('');
	let cut = $state<string[]>([]); // containers with more lines in the range than were sent
	let cleared = $state(false);
	let settling = $state(false); // just opened: the first lines may still be on their way
	let filter = $state('');
	let only = $state(''); // one container of a merged log; '' shows all
	let minLevel = $state<'all' | 'warn' | 'error'>('all');
	let follow = $state(true);
	let wrap = $state(true);
	let ended = $state<string[]>([]); // containers whose log ended while others go on
	let gone = $state<string[]>([]); // containers that no longer exist
	let status = $state<'connecting' | 'live' | 'ended' | 'lost'>('connecting');
	let box = $state<HTMLDivElement | null>(null);
	let source: EventSource | null = null;
	let nextId = 0;
	let lastTop = 0; // where the log was last scrolled to

	const time = new Intl.DateTimeFormat(locale, {
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit',
		hour12: false
	});
	const dayTime = new Intl.DateTimeFormat(locale, {
		day: 'numeric',
		month: 'short',
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit',
		hour12: false
	});
	const today = new Date().toDateString();
	// Time only for today's lines; older lines also show the day.
	function fmt(s: string) {
		if (!s) return '';
		const d = new Date(s);
		return (d.toDateString() === today ? time : dayTime).format(d);
	}
	const levelClass = { error: 'text-destructive', warn: 'text-status-pending', '': '' };
	// Filters only hide lines: picking a container must not reopen the stream, which
	// would drop the lines already read.
	const picked = $derived(merged && list.includes(only) ? only : '');
	const shown = $derived.by(() => {
		const q = filter.trim().toLowerCase();
		if (!q && !picked && minLevel === 'all') return lines;
		return lines.filter(
			(l) =>
				(!picked || l.container === picked) &&
				matchesLevel(l.text, minLevel) &&
				(!q || (merged ? l.container + ' ' + l.text : l.text).toLowerCase().includes(q))
		);
	});

	// Lines arrive in bursts (the backlog is up to 1000 at once): queue them and render
	// once per frame instead of once per line.
	let queue: Line[] = [];
	let frame = 0;
	let lastAt: Record<string, string> = {};
	function flush() {
		frame = 0;
		let next = lines.concat(queue);
		queue = [];
		// Docker's timestamps have a fixed width, so they sort as text.
		if (merged) next.sort((a, b) => (a.at < b.at ? -1 : a.at > b.at ? 1 : a.id - b.id));
		if (next.length > MAX_LINES) {
			next = next.slice(next.length - MAX_LINES);
			trimmed = true;
		}
		lines = next;
	}

	// A log that stops may belong to a container that is gone, where reconnecting cannot help.
	async function findGone(es: EventSource) {
		const { data } = await api.GET('/containers').catch(() => ({ data: undefined }));
		if (!data || es !== source) return; // Docker unreachable, or a newer stream
		gone = list.filter((n) => !data.items.some((c) => c.name === n));
	}

	function connect() {
		source?.close();
		cancelAnimationFrame(frame);
		frame = 0;
		queue = [];
		lines = [];
		trimmed = false;
		ended = [];
		gone = [];
		cut = [];
		cleared = false;
		settling = false;
		lastTop = 0;
		lastAt = {};
		status = 'connecting';
		const es = new EventSource(`${apiBase}/containers/logs?${logsQuery(list, tail, range)}`);
		source = es;
		es.onopen = () => {
			status = 'live';
			settling = true;
			setTimeout(() => es === source && (settling = false), 1000);
		};
		es.addEventListener('line', (e) => {
			const l = JSON.parse(e.data as string) as components['schemas']['ContainerLogLine'];
			// A line without a time stays right after the one before it.
			const at = (lastAt[l.container] = l.time || (lastAt[l.container] ?? ''));
			queue.push({ ...l, at, id: nextId++ });
			frame ||= requestAnimationFrame(flush);
		});
		es.addEventListener('cut', (e) => {
			cut = [...cut, (JSON.parse(e.data as string) as { container: string }).container];
		});
		es.addEventListener('ended', (e) => {
			ended = [...ended, (JSON.parse(e.data as string) as { container: string }).container];
			void findGone(es);
		});
		es.addEventListener('end', () => {
			es.close();
			status = 'ended';
		});
		// EventSource would reconnect by itself and replay the backlog as duplicates, so
		// stop and let the user reconnect.
		es.onerror = () => {
			es.close();
			if (status !== 'ended') status = 'lost';
			void findGone(es);
		};
	}

	$effect(() => {
		void key;
		void tail;
		void range;
		connect();
		return () => {
			source?.close();
			cancelAnimationFrame(frame);
		};
	});

	// Keep the newest line in view while following.
	$effect(() => {
		void shown;
		if (follow)
			requestAnimationFrame(() => {
				// Checked again: the user may have scrolled up since.
				if (follow && box) box.scrollTop = box.scrollHeight;
			});
	});

	function onscroll() {
		if (!box) return;
		const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 24;
		// Only a move up stops following. New lines can land between a scroll and its event,
		// and emptying the log for a new stream scrolls it to the top.
		if (atBottom) follow = true;
		else if (box.scrollTop < lastTop) follow = false;
		lastTop = box.scrollTop;
	}

	// The one note that lines are missing. The viewer's own limit drops lines of any container.
	const missing = $derived.by(() => {
		if (trimmed) return L.trimmed(MAX_LINES);
		const names = picked ? cut.filter((n) => n === picked) : cut;
		if (!names.length) return '';
		return L.cut(MAX_TAIL, merged ? names.map((n) => labels.get(n)?.text ?? n).join(', ') : '');
	});
	const emptyText = $derived.by(() => {
		if (lines.length) return L.noMatch;
		if (status === 'connecting' || (status === 'live' && settling && !cleared)) return L.loading;
		return range && !cleared && status !== 'lost' ? L.noLinesInRange : L.noLines;
	});
	const statusText = $derived(
		{ connecting: L.connecting, live: L.live, ended: L.ended, lost: L.lost }[status]
	);
</script>

<!-- A page kept in the back/forward cache would keep its stream open, and a browser allows
     only about six connections per server. -->
<svelte:window
	onpagehide={() => source?.close()}
	onpageshow={(e: PageTransitionEvent) => e.persisted && connect()}
/>

<div class="flex h-full min-h-0 flex-col gap-3">
	<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
		<p class="flex items-center gap-1.5 text-sm text-muted-foreground" aria-live="polite">
			<span
				class="size-2 rounded-full {status === 'live' ? 'bg-status-up' : 'bg-status-pending'}"
				aria-hidden="true"
			></span>
			{statusText}
		</p>
		{#if merged && status === 'live' && ended.length}
			<p class="text-sm text-muted-foreground">{L.someEnded(ended.join(', '))}</p>
		{/if}
		{#if missing}
			<p role="status" class="min-w-0 text-sm break-words text-muted-foreground">{missing}</p>
		{/if}
		{#if gone.length}
			<p role="alert" class="min-w-0 text-sm break-words text-status-pending">
				<TriangleAlert class="inline size-4" aria-hidden="true" />
				{L.gone(gone.join(', '))}
			</p>
			<Button variant="outline" size="sm" href={editHref ?? resolve('/containers')}>
				{editHref ? L.editMonitor : L.back}
			</Button>
		{/if}
		{#if gone.length < list.length && (status === 'lost' || status === 'ended' || ended.length)}
			<Button variant="outline" size="sm" onclick={connect}>{L.reconnect}</Button>
		{/if}
	</div>

	<div class="flex flex-wrap items-end gap-x-2 gap-y-3">
		{#if merged}
			<div class="grid min-w-0 gap-1">
				<Label for="only" class="text-xs">{L.source}</Label>
				<NativeSelect.Root id="only" bind:value={only} class="h-8 max-w-56" size="sm">
					<NativeSelect.Option value="">{L.allSources(list.length)}</NativeSelect.Option>
					{#each list as n (n)}
						<NativeSelect.Option value={n}>{labels.get(n)?.text ?? n}</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			</div>
		{/if}
		<div class="grid gap-1">
			<Label for="range" class="text-xs">{L.range}</Label>
			<NativeSelect.Root id="range" bind:value={range} class="h-8" size="sm">
				<NativeSelect.Option value="">{L.rangeLive}</NativeSelect.Option>
				{#each LOG_RANGES as r (r)}
					<NativeSelect.Option value={r}>{L.ranges[r]}</NativeSelect.Option>
				{/each}
			</NativeSelect.Root>
		</div>
		<div class="grid gap-1">
			<Label for="level" class="text-xs">{L.level}</Label>
			<NativeSelect.Root id="level" bind:value={minLevel} class="h-8" size="sm">
				<NativeSelect.Option value="all">{L.levelAll}</NativeSelect.Option>
				<NativeSelect.Option value="warn">{L.levelWarn}</NativeSelect.Option>
				<NativeSelect.Option value="error">{L.levelError}</NativeSelect.Option>
			</NativeSelect.Root>
		</div>
		<div class="grid max-w-56 flex-1 basis-28 gap-1">
			<Label for="filter" class="text-xs">{L.filter}</Label>
			<Input id="filter" type="search" bind:value={filter} class="h-8" />
		</div>
		{#if !range}
			<div class="grid gap-1">
				<Label for="tail" class="text-xs">{L.tail}</Label>
				<NativeSelect.Root id="tail" bind:value={tail} class="h-8">
					{#each ['100', '200', '500', '1000'] as n (n)}
						<NativeSelect.Option value={n}>{L.lines(Number(n))}</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			</div>
		{/if}
		<div class="flex items-center gap-2 pb-1.5">
			<Checkbox id="wrap" bind:checked={wrap} />
			<Label for="wrap" class="text-sm font-normal">{L.wrap}</Label>
		</div>
		<div class="ml-auto flex gap-1">
			<Button
				variant="outline"
				size="sm"
				onclick={() => {
					lines = [];
					trimmed = false;
					cut = [];
					cleared = true;
				}}
			>
				{L.clear}
			</Button>
		</div>
	</div>

	<div class="relative min-h-0 flex-1">
		<!-- aria-live off: a backlog of 1000 lines must not be read out. Scroll anchoring moves the
		     log up when old lines are dropped, which would look like the user leaving the end. -->
		<!-- svelte-ignore a11y_no_noninteractive_tabindex (keyboard users must be able to scroll the log) -->
		<div
			bind:this={box}
			{onscroll}
			role="log"
			aria-live="off"
			aria-label={L.logLabel(list.join(', '))}
			tabindex="0"
			style:overflow-anchor={follow ? 'none' : 'auto'}
			class="h-full overflow-auto rounded-xl border bg-card p-3 font-mono text-xs leading-5"
		>
			{#if shown.length === 0}
				<p class="text-muted-foreground">{emptyText}</p>
			{/if}
			{#each shown as l (l.id)}
				<div
					class="flex gap-x-3 {merged ? 'flex-wrap sm:flex-nowrap' : ''} {levelClass[
						logLevel(l.text)
					]}"
					data-stream={l.stream || undefined}
				>
					<time
						class="shrink-0 text-muted-foreground tabular-nums select-none"
						datetime={l.time}
						title={l.time}
					>
						{fmt(l.time)}
					</time>
					{#if merged}
						<span
							class="shrink-0 truncate font-semibold text-[oklch(0.48_0.13_var(--hue))] sm:w-32 dark:text-[oklch(0.8_0.12_var(--hue))]"
							style="--hue: {labels.get(l.container)?.hue ?? 0}"
							title={l.container}
						>
							{labels.get(l.container)?.text ?? l.container}
						</span>
					{/if}
					<span
						class="{wrap ? 'break-all whitespace-pre-wrap' : 'whitespace-pre'} {merged
							? 'basis-full sm:basis-auto'
							: ''}"
					>
						{l.text}
					</span>
				</div>
			{/each}
		</div>
		{#if !follow}
			<Button
				size="sm"
				class="absolute right-4 bottom-4 shadow"
				onclick={() => {
					follow = true;
				}}
			>
				<ArrowDown aria-hidden="true" />{L.toBottom}
			</Button>
		{/if}
	</div>
</div>
