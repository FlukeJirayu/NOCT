<script lang="ts">
	import { resolve } from '$app/paths';
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import CirclePause from '@lucide/svelte/icons/circle-pause';
	import ListChecks from '@lucide/svelte/icons/list-checks';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import type { components } from '#lib/api/schema.js';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import RamBar from '#lib/components/ram-bar.svelte';
	import StatusGrid from '#lib/components/status-grid.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import {
		chooseCards,
		conditionKind,
		groupByProject,
		parseProjectChoice,
		projectCards
	} from '#lib/containers.js';
	import { formatBytes, nearLimit } from '#lib/memory.js';
	import { t } from '#lib/strings.js';

	type Schemas = components['schemas'];
	type Props = {
		// undefined while loading; items is null when Docker could not be read
		list: { items: Schemas['Container'][] | null; off: boolean } | undefined;
		stale: boolean; // the last refresh failed; list is from before it
		memory: Schemas['ContainerMemory'][];
		heavy: Schemas['ContainerMemory'][]; // those near their limit or growing
		totalBytes: number | undefined; // undefined when the server's RAM cannot be read
		onretry: () => unknown;
	};
	let { list, stale, memory, heavy, totalBytes, onretry }: Props = $props();

	const L = t.overview.projects;
	const C = t.containers;
	const MAX_CARDS = 6; // projects shown until the user chooses
	const MAX_SQUARES = 24;

	const warnings = $derived(
		heavy.map((c) => ({
			project: c.project,
			name: c.name,
			reason: nearLimit(c) ? ('nearLimit' as const) : ('growing' as const)
		}))
	);
	// While Docker has not answered, the RAM reading tells which projects are running. The
	// placeholders take their size from it, so that the page below does not move much.
	const cards = $derived(
		projectCards<Omit<Schemas['Container'], 'image'>>(
			list
				? (list.items ?? [])
				: memory.map((m) => ({ ...m, state: 'running', health: '', status: '' })),
			memory,
			warnings
		)
	);
	const projects = $derived(cards.filter((c) => c.project));

	const CHOICE_KEY = 'noct.overview.projects';
	let choice = $state.raw(readChoice());
	const { shown, hidden, hiddenProblems, gone } = $derived(chooseCards(cards, choice, MAX_CARDS));

	function readChoice() {
		try {
			return parseProjectChoice(localStorage.getItem(CHOICE_KEY));
		} catch {
			return null; // storage is blocked
		}
	}
	function setChoice(next: string[] | null) {
		choice = next;
		try {
			if (next) localStorage.setItem(CHOICE_KEY, JSON.stringify(next));
			else localStorage.removeItem(CHOICE_KEY);
		} catch {
			// Storage is blocked or full: the choice lasts until the page is left.
		}
	}
	// The first change starts from what is on the page.
	const current = () => choice ?? shown.map((c) => c.project);
	const toggle = (project: string, on: boolean) =>
		setChoice(on ? [...current(), project] : current().filter((p) => p !== project));

	const projectUrl = (project: string) =>
		`${resolve('/containers')}?project=${encodeURIComponent(project)}`;

	function cell(c: (typeof cards)[number]['items'][number]) {
		const kind = conditionKind(c.condition);
		return {
			key: c.name,
			label: [
				c.name,
				C.states[c.state] ?? c.state,
				c.health && (C.health[c.health] ?? c.health),
				c.condition === 'nearLimit' && t.memory.nearLimit,
				c.condition === 'growing' && t.memory.growing,
				kind === 'paused' && c.status // Docker's words, with the exit code
			]
				.filter(Boolean)
				.join(' · '),
			state: kind === 'paused' ? ('idle' as const) : kind
		};
	}

	function summary({ stopped = 0, idle, ...counts }: (typeof cards)[number]['counts']) {
		const parts = [
			idle ? L.counts.idle(stopped + idle) : stopped && L.counts.stopped(stopped),
			...(['restarting', 'unhealthy', 'starting', 'nearLimit', 'growing'] as const).map(
				(k) => counts[k] && L.counts[k](counts[k])
			)
		];
		return parts.filter(Boolean).join(', ') || L.allRunning;
	}
</script>

{#snippet option(id: string, label: string, checked: boolean, onchange: (on: boolean) => void)}
	<div class="flex min-h-10 items-center gap-2">
		<Checkbox {id} {checked} onCheckedChange={onchange} />
		<Label for={id} class="min-w-0 flex-1 py-2.5 leading-snug font-normal wrap-anywhere">
			{label}
		</Label>
	</div>
{/snippet}

{#snippet chooser()}
	<Dialog.Root>
		<Dialog.Trigger disabled={!list}>
			{#snippet child({ props })}
				<Button variant="outline" size="sm" {...props}>
					<ListChecks aria-hidden="true" />{L.choose}
				</Button>
			{/snippet}
		</Dialog.Trigger>
		<Dialog.Content class="max-h-[90dvh] gap-4 overflow-y-auto">
			<Dialog.Header>
				<Dialog.Title class="pr-8 leading-snug">{L.chooseTitle}</Dialog.Title>
				<Dialog.Description>{L.chooseBody}</Dialog.Description>
			</Dialog.Header>
			{@render option('projects-automatic', L.automatic(MAX_CARDS), !choice, (on) =>
				setChoice(on ? null : current())
			)}
			<div
				role="group"
				aria-label={L.chooseTitle}
				class="max-h-76 overflow-y-auto rounded-md border px-3 py-1"
			>
				<!-- By name: a problem that comes or goes must not move a row under the pointer. -->
				{#each groupByProject(cards) as { project } (project)}
					{@render option(
						`project-${project}`,
						project || C.noProject,
						shown.some((c) => c.project === project),
						(on) => toggle(project, on)
					)}
				{/each}
			</div>
			{#if gone}<p class="text-muted-foreground">{L.gone(gone)}</p>{/if}
		</Dialog.Content>
	</Dialog.Root>
{/snippet}

<section aria-labelledby="projects" aria-busy={!list}>
	<div class="mb-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
		<h2 id="projects" class="font-semibold">{L.title}</h2>
		<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
			{#if hidden}
				<a
					href={resolve('/containers')}
					class="inline-flex items-center gap-1 text-[0.8125rem] text-link hover:underline"
				>
					{#if choice && hiddenProblems}
						<TriangleAlert class="size-4 shrink-0 text-status-pending" aria-hidden="true" />
					{/if}
					{choice ? L.hidden(hidden, hiddenProblems) : L.showAll(projects.length)}
				</a>
			{/if}
			{#if cards.length}{@render chooser()}{/if}
		</div>
	</div>
	{#if !list}
		<span class="sr-only">{t.home.loading}</span>
		<div class="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
			{#each shown as card (card.project)}
				<!-- The same heights as a real card. -->
				<div class="flex min-w-0 flex-col gap-3 panel p-4">
					<Skeleton class="h-6 w-32" />
					<div>
						<div class="flex flex-wrap gap-1.5">
							{#each card.items.slice(0, MAX_SQUARES) as c (c.name)}
								<Skeleton class="size-7" />
							{/each}
						</div>
						{#if card.items.length > MAX_SQUARES}<Skeleton class="mt-1 h-7 w-16" />{/if}
					</div>
					<Skeleton class="h-5 w-40" />
					<div>
						{#if totalBytes}<Skeleton class="my-4 h-2" />{/if}
						<Skeleton class="h-5 w-32" />
					</div>
				</div>
			{:else}
				<div class="panel p-4"><Skeleton class="h-5 w-40" /></div>
			{/each}
		</div>
	{:else if list.off}
		<p class="panel p-4 text-sm text-muted-foreground sm:p-4.5">
			{C.offTitle} ·
			<a href={resolve('/containers')} class="text-link hover:underline">{t.memory.dockerHow}</a>
		</p>
	{:else if !list.items}
		<div class="panel"><LoadFailed text={C.error} {onretry} /></div>
	{:else if cards.length && !shown.length}
		<p class="panel p-4 text-sm text-muted-foreground sm:p-4.5">{L.noneShown}</p>
	{:else if !shown.length}
		<p class="panel p-4 text-sm text-muted-foreground sm:p-4.5">{C.empty}</p>
	{:else}
		<ul class="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
			{#each shown as card (card.project)}
				{const name = $derived(card.project || C.noProject)}
				{const hidden = $derived(card.items.length - MAX_SQUARES)}
				{const percent = $derived(
					totalBytes && card.read === card.expected ? (card.usedBytes / totalBytes) * 100 : null
				)}
				<li class="flex min-w-0 flex-col gap-3 panel p-4">
					<div class="flex items-baseline justify-between gap-3">
						<h3 class="min-w-0 font-semibold">
							<!-- eslint-disable svelte/no-navigation-without-resolve -- projectUrl resolves -->
							<a
								href={projectUrl(card.project)}
								title={name}
								class="-mx-1 block truncate px-1 -outline-offset-2 hover:underline"
							>
								{name}
							</a>
						</h3>
						<span class="shrink-0 text-[0.8125rem] text-muted-foreground tabular-nums">
							{L.containers(card.items.length)}
						</span>
					</div>
					<div>
						<StatusGrid cells={card.items.slice(0, MAX_SQUARES).map(cell)} />
						{#if hidden > 0}
							<!-- eslint-disable svelte/no-navigation-without-resolve -- projectUrl resolves -->
							<a
								href={projectUrl(card.project)}
								class="mt-1 inline-block py-1 text-[0.8125rem] text-link hover:underline"
							>
								{L.more(hidden)}<span class="sr-only">, {name}</span>
							</a>
							<!-- eslint-enable svelte/no-navigation-without-resolve -->
						{/if}
					</div>
					<p class="flex items-start gap-1.5 text-sm">
						{#if card.problem}
							<TriangleAlert
								class="mt-0.5 size-4 shrink-0 text-status-pending"
								aria-hidden="true"
							/>
						{:else if card.counts.stopped || card.counts.idle}
							<CirclePause class="mt-0.5 size-4 shrink-0 text-status-paused" aria-hidden="true" />
						{:else}
							<CircleCheck class="mt-0.5 size-4 shrink-0 text-status-up" aria-hidden="true" />
						{/if}
						{summary(card.counts)}
					</p>
					{#if card.expected}
						<div class="mt-auto text-[0.8125rem] text-muted-foreground tabular-nums">
							{#if percent !== null}
								<RamBar
									parts={[
										{ color: 'bg-chart-1', share: Math.min(100, percent) },
										{ color: 'bg-foreground/15', share: 100 - percent }
									]}
								/>
							{/if}
							<p>
								{!card.read
									? L.noRam
									: card.read < card.expected
										? L.ramPartial(formatBytes(card.usedBytes), card.read, card.expected)
										: percent === null
											? L.ram(formatBytes(card.usedBytes))
											: L.ramOfServer(formatBytes(card.usedBytes), t.overview.ram.percent(percent))}
							</p>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
	<!-- Always in the page, so that a screen reader announces the text when it appears. -->
	<p role="status" class="text-sm text-muted-foreground {stale ? 'mt-2' : ''}">
		{stale ? L.stale : ''}
	</p>
</section>
