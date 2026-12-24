<script lang="ts">
	import { tick } from 'svelte';
	import { resolve } from '$app/paths';
	import BellPlus from '@lucide/svelte/icons/bell-plus';
	import Pause from '@lucide/svelte/icons/pause';
	import Play from '@lucide/svelte/icons/play';
	import Trash from '@lucide/svelte/icons/trash-2';
	import X from '@lucide/svelte/icons/x';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { failuresByReason } from '#lib/monitor-list.js';
	import { bulk } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';

	type Summary = components['schemas']['MonitorSummary'];
	type Props = {
		picked: Summary[];
		returnTo: HTMLElement | null; // takes the focus when the bar or the result closes
		onclear: () => void;
		ondone: (retry: number[]) => void; // the monitors worth another try
	};
	let { picked, returnTo, onclear, ondone }: Props = $props();
	const L = t.bulk;

	// What the open dialog, or the running action, is about. A copy: a row that is deleted
	// elsewhere leaves `picked`, but the result must still name it.
	let targets = $state.raw<{ id: number; name: string }[]>([]);
	let dialog = $state<'attach' | 'delete' | null>(null);
	let busy = $state(false);
	let result = $state.raw<{
		done: number;
		failed: number;
		reasons: ReturnType<typeof failuresByReason>;
	} | null>(null);
	let resultEl = $state<HTMLElement | null>(null);

	let channels = $state.raw<components['schemas']['Notification'][] | undefined>(); // unset: not loaded
	let channelIds = $state<number[]>([]);

	function start() {
		targets = picked.map(({ id, name }) => ({ id, name }));
		result = null;
	}

	async function loadChannels() {
		const { data } = await api.GET('/notifications').catch(() => ({ data: undefined }));
		channels = data?.items;
	}

	// Opens after the channels are here, so that focus starts on the first one.
	async function openAttach() {
		start();
		channelIds = [];
		await loadChannels();
		dialog = 'attach';
	}

	function openDelete() {
		start();
		dialog = 'delete';
	}

	async function run(
		action: components['schemas']['BulkInput']['action'],
		notificationIds?: number[]
	) {
		busy = true;
		const r = await bulk(
			action,
			targets.map((m) => m.id),
			notificationIds
		);
		busy = false;
		result = {
			done: r.done.length,
			failed: r.failed.length,
			reasons: failuresByReason(r.failed, targets)
		};
		ondone(r.failed.filter((f) => f.reason === 'error').map((f) => f.id));
		if (dialog) {
			dialog = null; // focus moves in closed(), after the dialog lets go of it
			return;
		}
		await tick();
		resultEl?.focus();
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
				class="flex items-start gap-2 panel py-2 pr-2 pl-4 text-sm shadow-md"
			>
				<div class="min-w-0 flex-1 py-1.5">
					<p class="font-semibold">{L.result(result.done, result.failed)}</p>
					{#if result.failed}
						<ul class="mt-1 max-h-40 overflow-y-auto">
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
					disabled={busy}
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
						disabled={busy}
						onclick={() => {
							start();
							void run('pause');
						}}
					>
						<Pause />{t.monitor.pause}
					</Button>
					<Button
						variant="outline"
						disabled={busy}
						onclick={() => {
							start();
							void run('resume');
						}}
					>
						<Play />{t.monitor.resume}
					</Button>
					<Button variant="outline" disabled={busy} onclick={openAttach}>
						<BellPlus />{L.attach}
					</Button>
					<Button variant="destructive" disabled={busy} onclick={openDelete}>
						<Trash />{t.monitor.delete}
					</Button>
				</div>
			</div>
		{/if}
	</div>
{/if}

<Dialog.Root bind:open={() => dialog === 'attach', (open) => (dialog = open ? 'attach' : null)}>
	<Dialog.Content class="max-h-[90dvh] overflow-y-auto" onCloseAutoFocus={closed}>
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
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (dialog = null)}>{t.monitor.cancel}</Button>
			{#if channels?.length}
				<Button
					disabled={busy || !channelIds.length}
					onclick={() => run('attach', $state.snapshot(channelIds))}
				>
					{L.attachConfirm}
				</Button>
			{/if}
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root bind:open={() => dialog === 'delete', (open) => (dialog = open ? 'delete' : null)}>
	<!-- Focus starts on Cancel, the first button. -->
	<Dialog.Content onCloseAutoFocus={closed}>
		<Dialog.Header>
			<Dialog.Title class="pr-8">{L.deleteTitle(targets.length)}</Dialog.Title>
			<Dialog.Description>{L.deleteBody}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (dialog = null)}>
				{t.monitor.cancel}
			</Button>
			<Button variant="destructive" disabled={busy} onclick={() => run('delete')}>
				{t.monitor.deleteConfirm}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
