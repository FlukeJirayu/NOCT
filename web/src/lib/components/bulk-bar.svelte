<script lang="ts">
	import { tick } from 'svelte';
	import { resolve } from '$app/paths';
	import BellPlus from '@lucide/svelte/icons/bell-plus';
	import Pause from '@lucide/svelte/icons/pause';
	import Pin from '@lucide/svelte/icons/pin';
	import PinOff from '@lucide/svelte/icons/pin-off';
	import Play from '@lucide/svelte/icons/play';
	import Trash from '@lucide/svelte/icons/trash-2';
	import Wrench from '@lucide/svelte/icons/wrench';
	import X from '@lucide/svelte/icons/x';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import StartMaintenanceDialog from '#lib/components/start-maintenance-dialog.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { deleteConfirmation, failuresByReason, type BulkProblem } from '#lib/monitor-list.js';
	import { bulk } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';

	type Summary = components['schemas']['MonitorSummary'];
	type Props = {
		picked: Summary[];
		returnTo: HTMLElement | null; // takes the focus when the bar or the result closes
		onclear: () => void;
		ondone: (acted: number[], retry: number[]) => void; // retry: those worth another try
	};
	let { picked, returnTo, onclear, ondone }: Props = $props();
	const L = t.bulk;
	const allPinned = $derived(picked.every((m) => m.pinned));

	type Action = components['schemas']['BulkInput']['action'];

	// What the open dialog lists, or the running action is about. A copy: an action does exactly
	// what the dialog listed, whatever happens to the rows meanwhile.
	let targets = $state.raw<{ id: number; name: string }[]>([]);
	let dialog = $state<'attach' | 'maintenance' | 'delete' | null>(null);
	let busy = $state<Action | 'load' | null>(null);
	let result = $state.raw<{
		done: number;
		failed: number;
		reasons: ReturnType<typeof failuresByReason>;
		problem?: BulkProblem;
	} | null>(null);
	let resultEl = $state<HTMLElement | null>(null);

	let channels = $state.raw<components['schemas']['Notification'][] | undefined>(); // unset: not loaded
	let channelIds = $state<number[]>([]);
	let typed = $state('');
	let typedEl = $state<HTMLElement | null>(null);

	function start() {
		targets = picked.map(({ id, name }) => ({ id, name }));
		result = null;
	}

	async function loadChannels() {
		const { data } = await api.GET('/notifications').catch(() => ({ data: undefined }));
		channels = data?.items;
	}

	// Opens after the channels are here, so that focus starts on the first one. The selection may
	// change meanwhile, so the targets are taken last.
	async function openAttach() {
		if (busy) return;
		busy = 'load';
		await loadChannels();
		busy = null;
		// The page may have opened another dialog, such as the delete dialog of one monitor.
		if (!picked.length || document.querySelector('[role="dialog"]')) return;
		start();
		channelIds = [];
		dialog = 'attach';
	}

	function openDelete() {
		start();
		typed = '';
		dialog = 'delete';
	}

	// A running action cannot be stopped, so its dialog stays until it is done.
	function setDialog(name: typeof dialog) {
		if (!busy) dialog = name;
	}

	async function run(action: Action, notificationIds?: number[]) {
		if (busy) return;
		busy = action;
		const ids = targets.map((m) => m.id);
		const r = await bulk(action, ids, notificationIds);
		busy = null;
		result = {
			done: r.done.length,
			failed: r.failed.length,
			reasons: failuresByReason(r.failed, targets),
			problem: r.problem
		};
		ondone(ids, [...r.failed.filter((f) => f.reason === 'error').map((f) => f.id), ...r.unsure]);
		if (dialog) {
			dialog = null; // focus moves in closed(), after the dialog lets go of it
			return;
		}
		await tick();
		resultEl?.focus();
	}

	function maintenanceStarted() {
		result = { done: targets.length, failed: 0, reasons: [] };
		ondone(
			targets.map((m) => m.id),
			[]
		);
	}

	// The button that opened the dialog is gone when nothing is selected any more.
	function closed(e: Event) {
		if (!result) return;
		e.preventDefault();
		resultEl?.focus();
	}
</script>

<!-- Always in the page, so that a screen reader announces the first change too. -->
<p class="sr-only" role="status">{picked.length ? L.count(picked.length) : ''}</p>

{#if picked.length || result}
	<div class="sticky bottom-2 z-10 flex flex-col gap-2">
		{#if result}
			<div
				bind:this={resultEl}
				tabindex="-1"
				role="group"
				aria-label={L.resultLabel}
				aria-describedby="bulk-result"
				class="flex items-start gap-2 panel py-2 pr-2 pl-4 text-sm shadow-md"
			>
				<div id="bulk-result" class="min-w-0 flex-1 py-1.5">
					{#if result.done || result.failed}
						<p class="font-semibold">{L.result(result.done, result.failed)}</p>
					{/if}
					{#if result.problem}
						<p class="wrap-anywhere">
							{L.problems[result.problem.kind]}
							{result.problem.detail}
						</p>
					{/if}
					{#if result.failed}
						<ul class="mt-1 max-h-20 overflow-y-auto sm:max-h-40">
							{#each result.reasons as { reason, names } (reason)}
								<li class="wrap-anywhere">
									{L.reasons[reason]}: {names.join(', ')}
								</li>
							{/each}
						</ul>
					{/if}
				</div>
				<Button
					variant="ghost"
					size="icon"
					class="text-muted-foreground"
					aria-label={t.close}
					onclick={() => {
						result = null;
						returnTo?.focus();
					}}
				>
					<X />
				</Button>
			</div>
		{/if}
		{#if picked.length}
			<div
				role="region"
				aria-label={L.region}
				class="flex flex-wrap items-center gap-2 panel p-2 pl-4 shadow-md"
			>
				<p class="mr-auto text-sm font-semibold tabular-nums">{L.count(picked.length)}</p>
				<Button
					variant="ghost"
					class="sm:order-last"
					disabled={!!busy}
					onclick={() => {
						onclear();
						returnTo?.focus();
					}}
				>
					<X />{L.clear}
				</Button>
				<div class="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:flex-wrap">
					<Button
						variant="outline"
						disabled={!!busy}
						onclick={() => {
							start();
							void run('pause');
						}}
					>
						<Pause />{t.monitor.pause}
					</Button>
					<Button
						variant="outline"
						disabled={!!busy}
						onclick={() => {
							start();
							void run('resume');
						}}
					>
						<Play />{t.monitor.resume}
					</Button>
					<Button
						variant="outline"
						disabled={!!busy}
						onclick={() => {
							start();
							void run(allPinned ? 'unpin' : 'pin');
						}}
					>
						{#if allPinned}<PinOff />{t.monitor.unpin}{:else}<Pin />{t.monitor.pin}{/if}
					</Button>
					<!-- Not disabled while it loads: it would lose the focus. -->
					<Button
						variant="outline"
						disabled={!!busy && busy !== 'load'}
						aria-disabled={busy === 'load'}
						class="aria-disabled:opacity-50"
						onclick={openAttach}
					>
						<BellPlus />{busy === 'load' ? t.home.loading : L.attach}
					</Button>
					<Button
						variant="outline"
						disabled={!!busy}
						onclick={() => {
							start();
							dialog = 'maintenance';
						}}
					>
						<Wrench />{t.maintenance.start.action}
					</Button>
					<Button variant="destructive" disabled={!!busy} onclick={openDelete}>
						<Trash />{t.monitor.delete}
					</Button>
				</div>
			</div>
		{/if}
	</div>
{/if}

{#snippet names()}
	<!-- svelte-ignore a11y_no_noninteractive_tabindex (scrolls with the keyboard) -->
	<ul
		tabindex="0"
		aria-label={L.targets(targets.length)}
		class="max-h-40 overflow-y-auto rounded-md border px-3 py-2"
	>
		{#each targets as m (m.id)}<li class="wrap-anywhere">{m.name}</li>{/each}
	</ul>
{/snippet}

<Dialog.Root bind:open={() => dialog === 'attach', (open) => setDialog(open ? 'attach' : null)}>
	<Dialog.Content
		class="max-h-[90dvh] overflow-y-auto"
		showCloseButton={!busy}
		onCloseAutoFocus={closed}
	>
		<Dialog.Header>
			<Dialog.Title class="pr-8">{L.attachTitle(targets.length)}</Dialog.Title>
			<Dialog.Description>{L.attachBody}</Dialog.Description>
		</Dialog.Header>
		{#if !channels}
			<div role="alert" class="flex flex-wrap items-center gap-3">
				<p>{t.notify.loadFailed}</p>
				<Button size="sm" variant="outline" onclick={loadChannels}>{t.containers.retry}</Button>
			</div>
		{:else if channels.length === 0}
			<p class="text-muted-foreground">
				{t.monitor.noChannels} ·
				<a href={resolve('/notifications')} class="underline">{t.monitor.addChannel}</a>
			</p>
		{:else}
			<div class="grid" role="group" aria-label={t.notify.title}>
				{#each channels as c (c.id)}
					<div class="flex min-h-11 items-center gap-2">
						<Checkbox
							id="bulk-channel-{c.id}"
							disabled={!!busy}
							checked={channelIds.includes(c.id)}
							onCheckedChange={(on) =>
								(channelIds = on ? [...channelIds, c.id] : channelIds.filter((x) => x !== c.id))}
						/>
						<Label for="bulk-channel-{c.id}" class="min-w-0 flex-1 py-3 font-normal wrap-anywhere">
							{c.name}
						</Label>
					</div>
				{/each}
			</div>
		{/if}
		<details>
			<summary class="cursor-pointer py-2">{L.targets(targets.length)}</summary>
			{@render names()}
		</details>
		<Dialog.Footer>
			<Button variant="outline" disabled={!!busy} onclick={() => setDialog(null)}>
				{t.monitor.cancel}
			</Button>
			{#if channels?.length}
				<Button
					disabled={!channelIds.length}
					aria-disabled={!!busy}
					class="aria-disabled:opacity-50"
					onclick={() => run('attach', $state.snapshot(channelIds))}
				>
					{busy ? L.attaching : L.attachConfirm}
				</Button>
			{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

<StartMaintenanceDialog
	bind:open={() => dialog === 'maintenance', (open) => setDialog(open ? 'maintenance' : null)}
	{targets}
	onstarted={maintenanceStarted}
	onCloseAutoFocus={closed}
/>

<Dialog.Root bind:open={() => dialog === 'delete', (open) => setDialog(open ? 'delete' : null)}>
	<Dialog.Content
		class="max-h-[90dvh] overflow-y-auto"
		showCloseButton={!busy}
		onOpenAutoFocus={(e: Event) => {
			e.preventDefault();
			typedEl?.focus();
		}}
		onCloseAutoFocus={closed}
	>
		<Dialog.Header>
			<Dialog.Title class="pr-8">{L.deleteTitle(targets.length)}</Dialog.Title>
			<Dialog.Description>{L.deleteBody}</Dialog.Description>
		</Dialog.Header>
		{@render names()}
		<div class="grid gap-2">
			<Label for="bulk-confirm">{L.deleteType(targets.length)}</Label>
			<Input
				id="bulk-confirm"
				bind:ref={typedEl}
				bind:value={typed}
				placeholder={deleteConfirmation(targets)}
				readonly={!!busy}
				autocomplete="off"
			/>
		</div>
		<Dialog.Footer>
			<Button variant="outline" disabled={!!busy} onclick={() => setDialog(null)}>
				{t.monitor.cancel}
			</Button>
			<Button
				variant="destructive"
				disabled={typed !== deleteConfirmation(targets)}
				aria-disabled={!!busy}
				class="aria-disabled:opacity-50"
				onclick={() => run('delete')}
			>
				{busy ? L.deleting : t.monitor.deleteConfirm}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
