<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import type { components } from '#lib/api/schema.js';
	import { t } from '#lib/strings.js';

	type Line = components['schemas']['ContainerLogLine'] & { id: number };
	const L = t.containers;
	const MAX_LINES = 5000; // kept in memory; older lines are dropped
	const name = $derived(page.params.name ?? '');

	let lines = $state.raw<Line[]>([]);
	let trimmed = $state(false);
	let tail = $state('200');
	let filter = $state('');
	let follow = $state(true);
	let wrap = $state(true);
	let status = $state<'connecting' | 'live' | 'ended' | 'lost'>('connecting');
	let box = $state<HTMLDivElement | null>(null);
	let source: EventSource | null = null;
	let nextId = 0;

	const time = new Intl.DateTimeFormat('th-TH', {
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit',
		hour12: false
	});
	const dayTime = new Intl.DateTimeFormat('th-TH', {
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
	// Colour by the level word in the line, as most log viewers do. stderr alone says
	// little: many programs (Go's slog, Python logging) write every line there.
	function level(text: string) {
		if (/\b(error|fatal|panic|critical)\b/i.test(text)) return 'text-destructive';
		if (/\bwarn(ing)?\b/i.test(text)) return 'text-status-pending';
		return '';
	}
	const shown = $derived.by(() => {
		const q = filter.trim().toLowerCase();
		return q ? lines.filter((l) => l.text.toLowerCase().includes(q)) : lines;
	});

	// Lines arrive in bursts (the backlog is up to 1000 at once): queue them and render
	// once per frame instead of once per line.
	let queue: Line[] = [];
	let frame = 0;
	function flush() {
		frame = 0;
		let next = lines.concat(queue);
		queue = [];
		if (next.length > MAX_LINES) {
			next = next.slice(next.length - MAX_LINES);
			trimmed = true;
		}
		lines = next;
	}

	function connect() {
		source?.close();
		cancelAnimationFrame(frame);
		frame = 0;
		queue = [];
		lines = [];
		trimmed = false;
		status = 'connecting';
		const es = new EventSource(`/api/v1/containers/${encodeURIComponent(name)}/logs?tail=${tail}`);
		source = es;
		es.onopen = () => (status = 'live');
		es.addEventListener('line', (e) => {
			const l = JSON.parse(e.data as string) as components['schemas']['ContainerLogLine'];
			queue.push({ ...l, id: nextId++ });
			frame ||= requestAnimationFrame(flush);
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
		};
	}

	$effect(() => {
		void name;
		void tail;
		connect();
		return () => {
			source?.close();
			cancelAnimationFrame(frame);
		};
	});

	// Keep the newest line in view while following.
	$effect(() => {
		void shown;
		if (follow && box) requestAnimationFrame(() => box && (box.scrollTop = box.scrollHeight));
	});

	function onscroll() {
		if (!box) return;
		const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 24;
		if (follow !== atBottom) follow = atBottom;
	}

	const statusText = $derived(
		{ connecting: L.connecting, live: L.live, ended: L.ended, lost: L.lost }[status]
	);
</script>

<svelte:head><title>{name} · {L.title} · {t.appName}</title></svelte:head>

<main class="mx-auto flex h-[calc(100dvh-3.5rem)] max-w-6xl flex-col gap-3 p-4 sm:p-6">
	<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
		<Button variant="ghost" size="sm" href={resolve('/containers')} class="-ml-2">
			<ArrowLeft aria-hidden="true" />{L.back}
		</Button>
		<h1 class="font-mono text-xl font-bold break-all">{name}</h1>
		<p class="ml-auto flex items-center gap-1.5 text-sm text-muted-foreground" aria-live="polite">
			<span
				class="size-2 rounded-full {status === 'live'
					? 'bg-status-up'
					: status === 'lost'
						? 'bg-status-down'
						: 'bg-status-pending'}"
				aria-hidden="true"
			></span>
			{statusText}
		</p>
		{#if status === 'lost' || status === 'ended'}
			<Button variant="outline" size="sm" onclick={connect}>{L.reconnect}</Button>
		{/if}
	</div>

	<div class="flex flex-wrap items-end gap-3">
		<div class="grid gap-1">
			<Label for="filter" class="text-xs">{L.filter}</Label>
			<Input id="filter" type="search" bind:value={filter} class="h-8 w-56" />
		</div>
		<div class="grid gap-1">
			<Label for="tail" class="text-xs">{L.tail}</Label>
			<NativeSelect.Root id="tail" bind:value={tail} class="h-8">
				{#each ['100', '200', '500', '1000'] as n (n)}
					<NativeSelect.Option value={n}>{L.lines(Number(n))}</NativeSelect.Option>
				{/each}
			</NativeSelect.Root>
		</div>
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
				}}
			>
				{L.clear}
			</Button>
		</div>
	</div>

	<div class="relative min-h-0 flex-1">
		<!-- svelte-ignore a11y_no_noninteractive_tabindex (keyboard users must be able to scroll the log) -->
		<div
			bind:this={box}
			{onscroll}
			role="log"
			aria-label={L.logLabel(name)}
			tabindex="0"
			class="h-full overflow-auto rounded-lg border bg-muted/40 p-3 font-mono text-xs leading-5"
		>
			{#if trimmed}<p class="mb-2 text-muted-foreground">{L.trimmed(MAX_LINES)}</p>{/if}
			{#if shown.length === 0}
				<p class="text-muted-foreground">{lines.length ? L.noMatch : L.noLines}</p>
			{/if}
			{#each shown as l (l.id)}
				<div class="flex gap-3 {level(l.text)}" data-stream={l.stream || undefined}>
					<time
						class="shrink-0 text-muted-foreground tabular-nums select-none"
						datetime={l.time}
						title={l.time}
					>
						{fmt(l.time)}
					</time>
					<span class={wrap ? 'break-all whitespace-pre-wrap' : 'whitespace-pre'}>{l.text}</span>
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
</main>
