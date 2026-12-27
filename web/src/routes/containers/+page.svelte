<script lang="ts">
	import { goto, invalidate } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import Activity from '@lucide/svelte/icons/activity';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Layers from '@lucide/svelte/icons/layers';
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import CirclePause from '@lucide/svelte/icons/circle-pause';
	import Clock from '@lucide/svelte/icons/clock';
	import ScrollText from '@lucide/svelte/icons/scroll-text';
	import Plus from '@lucide/svelte/icons/plus';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import GroupMonitors from '#lib/components/group-monitors.svelte';
	import { createGroups, grouping } from '#lib/group-monitors.svelte.js';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { formatBytes } from '#lib/memory.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import {
		containerKind as kind,
		filterContainers,
		groupByProject,
		groupOpen,
		groupPlans,
		type ContainerKind
	} from '#lib/containers.js';
	import type { components } from '#lib/api/schema.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Container = components['schemas']['Container'];
	let { data }: PageProps = $props();
	const L = t.containers;
	let q = $state('');
	let only = $state<ContainerKind | null>(null);
	const ALL = '*'; // not a valid Compose project name
	// Kept in the URL as ?project=, empty for the containers without one.
	const project = $derived(page.url.searchParams.get('project') ?? ALL);
	function setProject(value: string) {
		const query = value === ALL ? '' : `?project=${encodeURIComponent(value)}`;
		// eslint-disable-next-line svelte/no-navigation-without-resolve -- resolved, plus a query
		void goto(resolve('/containers') + query, { replace: true, reset: false });
	}
	const kinds: ContainerKind[] = ['up', 'pending', 'paused'];
	const counts = $derived(Object.groupBy(data.containers, (c) => kind(c)));
	// In the order of the groups below: by name, the containers without a project last.
	const projects = $derived(groupByProject(data.containers).map((g) => g.project));
	const inProject = $derived(project === ALL ? undefined : project);
	const projectGone = $derived(inProject !== undefined && !projects.includes(inProject));
	const filter = $derived({ q, kind: only, project: inProject });
	const shown = $derived(filterContainers(data.containers, filter));
	function clear() {
		q = '';
		only = null;
		if (project !== ALL) setProject(ALL);
	}

	const VIEW_KEY = 'noct.containers.view';
	let grouped = $state(localStorage.getItem(VIEW_KEY) !== 'separate');
	function setGrouped(on: boolean) {
		grouped = on;
		localStorage.setItem(VIEW_KEY, on ? 'grouped' : 'separate');
	}
	// Groups the user opened. All start closed: the header counts what is not up.
	const opened = $state<Record<string, boolean>>({});

	// One monitor per project. Nothing is offered before the monitor list is here: a project
	// that has a group must not get a second one.
	const plans = $derived(monitors.loaded ? groupPlans(data.containers, monitors.items) : []);
	const planOf = $derived(new Map(plans.map((p) => [p.project, p])));
	const pending = $derived(plans.filter((p) => p.monitorId === null));
	let asking = $state<string[] | null>(null);
	// One click when nothing has to be decided. A project whose containers have monitors of
	// their own asks whether the group replaces them.
	function addGroup(project: string) {
		const plan = planOf.get(project);
		if (!plan) return;
		if (plan.singles.length) asking = [project];
		else void createGroups([plan], false);
	}

	const groups = $derived(
		groupByProject(shown).map((g) => {
			const count = (k: ContainerKind) => g.items.filter((c) => kind(c) === k).length;
			const used = g.items.reduce((n, c) => n + (data.memory[c.name] ?? 0), 0);
			return {
				...g,
				up: count('up'),
				pending: count('pending'),
				paused: count('paused'),
				used,
				open: groupOpen(opened, g.project, filter)
			};
		})
	);
	const dockerHostExample = `services:
  docker-proxy:
    image: tecnativa/docker-socket-proxy
    environment: { CONTAINERS: 1 }
    volumes: ["/var/run/docker.sock:/var/run/docker.sock:ro"]
  noct:
    environment: { DOCKER_HOST: "tcp://docker-proxy:2375" }`;
</script>

{#snippet ram(bytes: number | undefined)}
	{#if bytes}
		<span class="text-sm text-muted-foreground tabular-nums" title={t.memory.title}>
			{formatBytes(bytes)}
		</span>
	{/if}
{/snippet}

{#snippet row(c: Container)}
	<li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 sm:px-4.5">
		<div class="grid min-w-48 flex-1 gap-0.5">
			<p class="truncate font-mono text-sm font-medium" title={c.name}>{c.name}</p>
			<p class="truncate text-xs text-muted-foreground" title={c.image}>{c.image}</p>
		</div>
		{@render ram(data.memory[c.name])}
		<span
			class="inline-flex items-center gap-1 text-sm font-medium text-status-{kind(c)}"
			title={c.status}
		>
			{#if kind(c) === 'up'}<CircleCheck class="size-4" aria-hidden="true" />
			{:else if kind(c) === 'pending'}<Clock class="size-4" aria-hidden="true" />
			{:else}<CirclePause class="size-4" aria-hidden="true" />{/if}
			{L.states[c.state] ?? c.state}{c.health ? ` · ${L.health[c.health]}` : ''}
		</span>
		<div class="flex gap-1" role="group" aria-label={L.actionsFor(c.name)}>
			<Button variant="outline" size="sm" href={resolve('/containers/[name]', { name: c.name })}>
				<ScrollText aria-hidden="true" />{L.logs}
			</Button>
			<Button
				variant="ghost"
				size="sm"
				href="{resolve('/monitors/new')}?container={encodeURIComponent(c.name)}"
			>
				<Plus aria-hidden="true" />{L.addMonitor}
			</Button>
		</div>
	</li>
{/snippet}

<main class="page">
	<PageHeader title={L.title} />

	{#if data.off}
		<div class="grid gap-3 panel p-4 sm:p-4.5">
			<h2 class="font-semibold">{L.offTitle}</h2>
			<p class="text-sm text-muted-foreground">{L.offBody}</p>
			<pre class="overflow-x-auto rounded-md bg-muted p-3 text-xs">{dockerHostExample}</pre>
			<Button
				variant="outline"
				class="justify-self-start"
				onclick={() => invalidate('app:containers')}
			>
				{L.retry}
			</Button>
		</div>
	{:else if data.error !== null}
		<div class="panel">
			<LoadFailed text={L.error} detail={data.error} onretry={() => invalidate('app:containers')} />
		</div>
	{:else}
		<div class="flex flex-wrap items-center gap-3">
			<Input
				type="search"
				bind:value={q}
				placeholder={L.search}
				aria-label={L.search}
				class="max-w-xs"
			/>
			<div class="flex flex-wrap gap-1" role="group" aria-label={L.stateFilter}>
				<Button
					size="sm"
					variant={only === null ? 'secondary' : 'ghost'}
					aria-pressed={only === null}
					onclick={() => (only = null)}
				>
					{L.all} <span class="tabular-nums">{data.containers.length}</span>
				</Button>
				{#each kinds.filter((k) => counts[k] || only === k) as k (k)}
					<Button
						size="sm"
						variant={only === k ? 'secondary' : 'ghost'}
						aria-pressed={only === k}
						onclick={() => (only = only === k ? null : k)}
					>
						<span class="text-status-{k}">
							{#if k === 'up'}<CircleCheck aria-hidden="true" />
							{:else if k === 'pending'}<Clock aria-hidden="true" />
							{:else}<CirclePause aria-hidden="true" />{/if}
						</span>
						{L.kinds[k]} <span class="tabular-nums">{counts[k]?.length ?? 0}</span>
					</Button>
				{/each}
			</div>
			{#if projects.length > 1 || inProject !== undefined}
				<NativeSelect.Root
					bind:value={() => project, setProject}
					size="sm"
					aria-label={L.projectFilter}
				>
					<NativeSelect.Option value={ALL}>{L.allProjects}</NativeSelect.Option>
					{#each projectGone ? [...projects, project] : projects as p (p)}
						<NativeSelect.Option value={p}>{p || L.noProject}</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			{/if}
			<div class="flex gap-1" role="group" aria-label={L.view}>
				<Button
					size="sm"
					variant={grouped ? 'secondary' : 'ghost'}
					aria-pressed={grouped}
					onclick={() => setGrouped(true)}
				>
					{L.grouped}
				</Button>
				<Button
					size="sm"
					variant={grouped ? 'ghost' : 'secondary'}
					aria-pressed={!grouped}
					onclick={() => setGrouped(false)}
				>
					{L.separate}
				</Button>
			</div>
			<p class="ml-auto text-sm text-muted-foreground" aria-live="polite">
				{L.count(shown.length, data.containers.length)}
			</p>
			{#if pending.length > 1}
				<Button size="sm" onclick={() => (asking = pending.map((p) => p.project))}>
					<Layers aria-hidden="true" />{L.groupAll(pending.length)}
				</Button>
			{/if}
		</div>
		<GroupMonitors plans={pending} bind:open={asking} />
		{#if shown.length === 0}
			<div class="panel px-4 py-16 text-center">
				{#if data.containers.length && projectGone}
					<p class="mb-3 wrap-anywhere text-muted-foreground">
						{project ? L.projectGone(project) : L.noSearchMatch}
					</p>
					<Button variant="outline" onclick={clear}>{L.showAll}</Button>
				{:else if data.containers.length}
					<p class="mb-3 text-muted-foreground">{L.noSearchMatch}</p>
					<Button variant="outline" onclick={clear}>{L.clearSearch}</Button>
				{:else}
					<p class="mb-3 text-muted-foreground">{L.empty}</p>
					<Button variant="outline" onclick={() => invalidate('app:containers')}>{L.retry}</Button>
				{/if}
			</div>
		{:else}
			{#if grouped}
				<div class="grid gap-4">
					{#each groups as g (g.project)}
						<section class="overflow-hidden panel" aria-label={g.project || L.noProject}>
							<div class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2 sm:px-4.5">
								<h2 class="min-w-48 flex-1">
									<button
										type="button"
										class="flex w-full items-center gap-2 py-1 text-left font-semibold"
										aria-expanded={g.open}
										onclick={() => (opened[g.project] = !g.open)}
									>
										<ChevronRight
											class="size-4 shrink-0 transition-transform {g.open ? 'rotate-90' : ''}"
											aria-hidden="true"
										/>
										<span class="truncate" title={g.project || undefined}>
											{g.project || L.noProject}
										</span>
									</button>
								</h2>
								{@render ram(g.used)}
								<!-- Colour always comes with an icon and text. -->
								<p class="flex flex-wrap items-center gap-x-3 text-sm font-medium tabular-nums">
									{#if g.up === g.items.length}
										<span class="inline-flex items-center gap-1 text-status-up">
											<CircleCheck class="size-4" aria-hidden="true" />
											{L.upOf(g.up, g.items.length)}
										</span>
									{:else}
										<span class="text-muted-foreground">{L.upOf(g.up, g.items.length)}</span>
									{/if}
									{#if g.pending}
										<span class="inline-flex items-center gap-1 text-status-pending">
											<Clock class="size-4" aria-hidden="true" />
											{L.kinds.pending}
											{g.pending}
										</span>
									{/if}
									{#if g.paused}
										<span class="inline-flex items-center gap-1 text-status-paused">
											<CirclePause class="size-4" aria-hidden="true" />
											{L.kinds.paused}
											{g.paused}
										</span>
									{/if}
								</p>
								{#if planOf.get(g.project)?.monitorId != null}
									<Button
										variant="ghost"
										size="sm"
										href={resolve('/monitors/[id]', {
											id: String(planOf.get(g.project)?.monitorId)
										})}
									>
										<Activity aria-hidden="true" />{L.groupOpen}
									</Button>
								{:else if planOf.has(g.project)}
									<Button
										variant="outline"
										size="sm"
										disabled={grouping.busy}
										onclick={() => addGroup(g.project)}
									>
										<Plus aria-hidden="true" />{L.addGroupMonitor}
									</Button>
								{/if}
							</div>
							{#if g.open}
								<ul class="divide-y border-t bg-muted/40 sm:pl-6">
									{#each g.items as c (c.name)}{@render row(c)}{/each}
								</ul>
							{/if}
						</section>
					{/each}
				</div>
			{:else}
				<ul class="divide-y overflow-hidden panel">
					{#each shown as c (c.name)}{@render row(c)}{/each}
				</ul>
			{/if}
		{/if}
	{/if}
</main>
