<script lang="ts">
	import { untrack } from 'svelte';
	import { invalidate } from '$app/navigation';
	import CalendarClock from '@lucide/svelte/icons/calendar-clock';
	import CircleStop from '@lucide/svelte/icons/circle-stop';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash from '@lucide/svelte/icons/trash-2';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import EndMaintenanceDialog from '#lib/components/end-maintenance-dialog.svelte';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import MaintenanceDialog from '#lib/components/maintenance-dialog.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { covered, coverText, nextText, scheduleText, untilText } from '#lib/maintenance.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Window = components['schemas']['MaintenanceWindow'];
	let { data }: PageProps = $props();
	const L = t.maintenance;
	const PAST = 10; // rows until all are asked for

	let formOpen = $state(false);
	let editing = $state.raw<Window | null>(null);
	let acting = $state.raw<Window | null>(null); // what the end or delete dialog is about
	let endOpen = $state(false);
	let deleteOpen = $state(false);
	let deleteFailed = $state(false);
	let allPast = $state(false);
	const refresh = () => invalidate('app:maintenance');

	const time = (at: string | undefined) => Date.parse(at ?? '') || 0;
	const groups = $derived(
		(['active', 'upcoming', 'past'] as const)
			.map((state) => ({
				state,
				windows: (data.items ?? [])
					.filter((w) => w.state === state)
					.toSorted(
						state === 'past'
							? (a, b) =>
									time(b.schedule.endsAt ?? b.schedule.endDate) -
									time(a.schedule.endsAt ?? a.schedule.endDate)
							: (a, b) =>
									time((a.current ?? a.next)?.startsAt) - time((b.current ?? b.next)?.startsAt)
					)
			}))
			.filter((g) => g.windows.length)
	);

	// Again when a window starts or ends, and when the monitors say that something changed.
	$effect(() => {
		const edges = (data.items ?? []).flatMap((w) => [
			time(w.current?.endsAt) || Infinity,
			time(w.next?.startsAt) || Infinity
		]);
		const wait = Math.min(...edges) - Date.now() + 500;
		if (wait > 2 ** 31 - 1) return; // the longest that a timer can wait
		// A time that has passed: this device's clock is ahead of the server's.
		const timer = setTimeout(() => void refresh(), wait > 0 ? wait : 10_000);
		return () => clearTimeout(timer);
	});
	const inWindows = $derived(
		monitors.items
			.map((m) => `${m.id}:${m.maintenance?.windowId}:${m.maintenance?.startsAt}`)
			.join()
	);
	let seen = '';
	$effect(() => {
		const now = inWindows;
		untrack(() => {
			if (seen && seen !== now) void refresh();
			seen = now;
		});
	});

	function openForm(w: Window | null) {
		editing = w;
		formOpen = true;
	}

	async function remove() {
		if (!acting) return;
		const res = await api
			.DELETE('/maintenance/{windowId}', { params: { path: { windowId: acting.id } } })
			.catch(() => null);
		deleteFailed = !res?.response.ok && res?.response.status !== 404;
		if (deleteFailed) return;
		deleteOpen = false;
		await refresh();
	}
</script>

<main class="page">
	<PageHeader title={L.title}>
		<Button onclick={() => openForm(null)}><Plus />{L.add}</Button>
	</PageHeader>

	{#if !data.items}
		<div class="panel"><LoadFailed text={L.loadFailed} onretry={refresh} /></div>
	{:else if data.items.length === 0}
		<div class="panel px-4 py-16 text-center">
			<p class="mb-4 text-muted-foreground">{L.empty}</p>
			<Button variant="outline" onclick={() => openForm(null)}><Plus />{L.add}</Button>
		</div>
	{:else}
		<p class="max-w-3xl text-sm text-muted-foreground">{L.about}</p>
		{#each groups as { state, windows } (state)}
			<section aria-labelledby="group-{state}">
				<h2 id="group-{state}" class="mb-2 text-sm font-semibold text-muted-foreground">
					{L.groups[state]}
				</h2>
				<ul class="divide-y overflow-hidden panel">
					{#each state === 'past' && !allPast ? windows.slice(0, PAST) : windows as w (w.id)}
						{const targets = $derived(covered(w.target, monitors.items))}
						<li class="flex flex-wrap items-start gap-x-4 gap-y-2 px-4 py-3 sm:px-4.5">
							<div class="grid min-w-0 flex-[1_1_18rem] gap-1">
								<div class="flex flex-wrap items-center gap-2">
									<p class="font-medium wrap-anywhere">{w.name}</p>
									<StatusBadge
										status={state === 'active' ? 'maintenance' : 'ended'}
										icon={state === 'upcoming' ? CalendarClock : undefined}
										text={w.current
											? `${L.states.active} ${L.until(untilText(w.current.endsAt))}`
											: L.states[state]}
									/>
								</div>
								<p class="text-sm wrap-anywhere">
									{scheduleText(w.schedule)}{#if w.next && w.schedule.type === 'weekly'},
										{nextText(w.next.startsAt, w.schedule.timeZone)}{/if}
								</p>
								{#if monitors.loaded}
									<p
										class="text-sm wrap-anywhere text-muted-foreground"
										title={w.target.type === 'all'
											? undefined
											: targets.map((m) => m.name).join(', ')}
									>
										{coverText(w.target, monitors.items)}
									</p>
								{/if}
								{#if w.note}
									<p class="text-sm wrap-anywhere whitespace-pre-line text-muted-foreground">
										{w.note}
									</p>
								{/if}
							</div>
							<div class="flex gap-0.5" role="group" aria-label={L.actionsFor(w.name)}>
								{#if state === 'active'}
									<Button
										variant="outline"
										size="sm"
										onclick={() => {
											acting = w;
											endOpen = true;
										}}
									>
										<CircleStop />{L.end.action}
									</Button>
								{/if}
								<Button
									variant="ghost"
									size="icon-sm"
									aria-label={t.monitor.edit}
									title={t.monitor.edit}
									onclick={() => openForm(w)}
								>
									<Pencil />
								</Button>
								<Button
									variant="ghost"
									size="icon-sm"
									class="text-destructive"
									aria-label={t.monitor.delete}
									title={t.monitor.delete}
									onclick={() => {
										acting = w;
										deleteFailed = false;
										deleteOpen = true;
									}}
								>
									<Trash />
								</Button>
							</div>
						</li>
					{/each}
				</ul>
				{#if state === 'past' && !allPast && windows.length > PAST}
					<Button variant="outline" size="sm" class="mt-3" onclick={() => (allPast = true)}>
						{L.showPast(windows.length)}
					</Button>
				{/if}
			</section>
		{/each}
	{/if}
</main>

<MaintenanceDialog bind:open={formOpen} {editing} onsaved={refresh} />
{#if acting}
	<EndMaintenanceDialog
		bind:open={endOpen}
		windowId={acting.id}
		name={acting.name}
		onended={refresh}
	/>
{/if}

<Dialog.Root bind:open={deleteOpen}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title class="pr-8 leading-snug wrap-anywhere">
				{L.deleteTitle(acting?.name ?? '')}
			</Dialog.Title>
			<Dialog.Description>{L.deleteBody}</Dialog.Description>
		</Dialog.Header>
		{#if deleteFailed}
			<p role="alert" class="text-sm text-destructive">{t.monitor.deleteFailed}</p>
		{/if}
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (deleteOpen = false)}>{t.monitor.cancel}</Button>
			<Button variant="destructive" onclick={remove}>{t.monitor.delete}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
