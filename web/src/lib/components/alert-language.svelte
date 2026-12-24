<script lang="ts">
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
	const L = t.notify.language;

	let saved = $derived(settings);
	let choice = $derived(settings?.alertLanguage);
	let busy = false;
	let message = $state<{ ok?: boolean; error?: string }>({});

	async function save() {
		message = {};
		if (busy) return; // the loop sees the new choice
		busy = true;
		try {
			while (saved && choice !== saved.alertLanguage) {
				const { data } = await api.PUT('/settings', { body: { alertLanguage: choice } });
				if (!data) throw new Error('not saved');
				saved = data;
				message = { ok: true };
			}
		} catch {
			choice = saved?.alertLanguage;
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
		<div class="grid gap-4">
			<div class="grid gap-2">
				<Label for="alert-language">{L.label}</Label>
				<div class="flex flex-wrap items-center gap-3">
					<NativeSelect.Root
						id="alert-language"
						class="w-48"
						bind:value={choice}
						onchange={save}
						aria-describedby="alert-language-hint"
					>
						<NativeSelect.Option value="en" lang="en">English</NativeSelect.Option>
						<NativeSelect.Option value="th" lang="th">ไทย</NativeSelect.Option>
					</NativeSelect.Root>
					<p role="status" class="text-sm text-muted-foreground">{message.ok ? L.saved : ''}</p>
				</div>
				{#if message.error}
					<p role="alert" class="text-sm text-destructive">{message.error}</p>
				{/if}
				<p id="alert-language-hint" class="text-xs text-muted-foreground">{L.partial}</p>
			</div>
			<figure class="grid gap-2">
				<figcaption class="text-sm font-medium">{L.sample}</figcaption>
				<p
					lang={saved.alertLanguage}
					class="rounded-lg border bg-muted/40 p-3 text-sm wrap-anywhere whitespace-pre-line"
				>
					{saved.alertSample}
				</p>
			</figure>
		</div>
	{/if}
</FormSection>
