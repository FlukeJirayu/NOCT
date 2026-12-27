<script lang="ts">
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import FormSection from '#lib/components/form-section.svelte';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { t } from '#lib/strings.js';

	type Settings = components['schemas']['Settings'];
	type Props = { settings: Settings | null; onretry: () => void };
	let { settings, onretry }: Props = $props();
	const L = t.settings.auto;

	let saved = $derived(settings);
	let choice = $derived(settings?.dockerAutoMonitor);
	let busy = false;
	let message = $state<{ ok?: boolean; error?: string }>({});

	async function save() {
		message = {};
		if (busy) return; // the loop sees the new choice
		busy = true;
		try {
			while (saved && choice !== saved.dockerAutoMonitor) {
				const { data } = await api.PUT('/settings', { body: { dockerAutoMonitor: choice } });
				if (!data) throw new Error('not saved');
				saved = data;
				message = { ok: true };
			}
		} catch {
			choice = saved?.dockerAutoMonitor;
			message = { error: L.saveFailed };
		} finally {
			busy = false;
		}
	}
</script>

<FormSection title={L.title} description={L.hint}>
	{#if !saved}
		<LoadFailed text={L.loadFailed} {onretry} />
	{:else}
		<div class="grid gap-2">
			<Label for="auto-monitor">{L.label}</Label>
			<div class="flex flex-wrap items-center gap-3">
				<NativeSelect.Root
					id="auto-monitor"
					class="w-full sm:w-72"
					bind:value={choice}
					onchange={save}
					disabled={!saved.dockerConfigured}
					aria-describedby="auto-monitor-hint"
				>
					<NativeSelect.Option value="off">{L.off}</NativeSelect.Option>
					<NativeSelect.Option value="container">{L.container}</NativeSelect.Option>
					<NativeSelect.Option value="project">{L.project}</NativeSelect.Option>
				</NativeSelect.Root>
				<p role="status" class="text-sm text-muted-foreground">{message.ok ? L.saved : ''}</p>
			</div>
			{#if message.error}
				<p role="alert" class="text-sm text-destructive">{message.error}</p>
			{/if}
			<p id="auto-monitor-hint" class="text-xs text-muted-foreground">
				{#if saved.dockerConfigured}
					{L.note}
					<a class="underline underline-offset-2" href={resolve('/containers')}>{L.existing}</a>
				{:else}
					{L.noDocker}
				{/if}
			</p>
		</div>
	{/if}
</FormSection>
