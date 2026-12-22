<script lang="ts">
	import { invalidate } from '$app/navigation';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Send from '@lucide/svelte/icons/send';
	import Trash from '@lucide/svelte/icons/trash-2';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import NotificationDialog from '#lib/components/notification-dialog.svelte';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type Notification = components['schemas']['Notification'];
	let { data }: PageProps = $props();
	const L = t.notify;

	let formOpen = $state(false);
	let editing = $state<Notification | null>(null);
	let deleting = $state<Notification | null>(null);
	let deleteOpen = $state(false);
	// Result of the last test send per channel.
	let tests = $state<Record<number, { busy?: boolean; ok?: boolean; detail?: string }>>({});

	const fmt = new Intl.DateTimeFormat('th-TH', { dateStyle: 'medium', timeStyle: 'short' });
	const refresh = () => invalidate('app:notifications');

	async function test(n: Notification) {
		tests[n.id] = { busy: true };
		const { error, response } = await api.POST('/notifications/{notificationId}/test', {
			params: { path: { notificationId: n.id } }
		});
		tests[n.id] = response.ok
			? { ok: true }
			: {
					ok: false,
					detail: error?.detail ?? error?.title ?? t.errors.unknown
				};
	}

	async function remove() {
		if (!deleting) return;
		await api.DELETE('/notifications/{notificationId}', {
			params: { path: { notificationId: deleting.id } }
		});
		deleteOpen = false;
		await refresh();
	}
</script>

<svelte:head><title>{L.title} · {t.appName}</title></svelte:head>

<main class="mx-auto max-w-3xl p-4 sm:p-6">
	<div class="mb-4 flex items-center gap-3">
		<h1 class="text-2xl font-bold">{L.title}</h1>
		<Button
			class="ml-auto"
			onclick={() => {
				editing = null;
				formOpen = true;
			}}
		>
			<Plus />{L.add}
		</Button>
	</div>

	{#if data.items.length === 0}
		<p class="rounded-lg border border-dashed p-8 text-center text-muted-foreground">{L.empty}</p>
	{:else}
		<ul class="divide-y rounded-lg border">
			{#each data.items as n (n.id)}
				<li class="grid gap-2 px-4 py-3">
					<div class="flex flex-wrap items-center gap-2">
						<p class="font-medium">{n.name}</p>
						<Badge variant="outline">{L.types[n.type]}</Badge>
						{#if n.isDefault}<Badge variant="secondary">{L.defaultBadge}</Badge>{/if}
						<div class="ml-auto flex gap-0.5" role="group" aria-label={L.actionsFor(n.name)}>
							<Button
								variant="ghost"
								size="sm"
								disabled={tests[n.id]?.busy}
								onclick={() => test(n)}
							>
								<Send />{tests[n.id]?.busy ? L.testing : L.test}
							</Button>
							<Button
								variant="ghost"
								size="icon-sm"
								aria-label={t.monitor.edit}
								title={t.monitor.edit}
								onclick={() => {
									editing = n;
									formOpen = true;
								}}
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
									deleting = n;
									deleteOpen = true;
								}}
							>
								<Trash />
							</Button>
						</div>
					</div>
					{#if n.lastError && n.lastErrorAt}
						<p class="flex items-center gap-1.5 text-sm text-destructive">
							<TriangleAlert class="size-4 shrink-0" aria-hidden="true" />
							{L.lastError(n.lastError, fmt.format(new Date(n.lastErrorAt)))}
						</p>
					{/if}
					<p
						role="status"
						class="text-sm {tests[n.id]?.ok === false
							? 'text-destructive'
							: 'text-muted-foreground'}"
					>
						{#if tests[n.id]?.ok}{L.testOk}{:else if tests[n.id]?.ok === false}{L.testFailed(
								tests[n.id]?.detail ?? ''
							)}{/if}
					</p>
				</li>
			{/each}
		</ul>
	{/if}
</main>

<NotificationDialog bind:open={formOpen} {editing} onsaved={refresh} />

<Dialog.Root bind:open={deleteOpen}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{L.deleteTitle(deleting?.name ?? '')}</Dialog.Title>
			<Dialog.Description>{L.deleteBody}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (deleteOpen = false)}>{t.monitor.cancel}</Button>
			<Button variant="destructive" onclick={remove}>{t.monitor.delete}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
