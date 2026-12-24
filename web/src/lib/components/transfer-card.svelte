<script lang="ts">
	import { tick, type Snippet } from 'svelte';
	import { resolve } from '$app/paths';
	import Download from '@lucide/svelte/icons/download';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import Upload from '@lucide/svelte/icons/upload';
	import { api } from '#lib/api/client.js';
	import { isHttpsRequired } from '#lib/api/errors.js';
	import type { components } from '#lib/api/schema.js';
	import FormSection from '#lib/components/form-section.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { maxFileBytes, parseConfiguration, type Configuration } from '#lib/configuration.js';
	import { t } from '#lib/strings.js';

	type Result = components['schemas']['ImportResult'];
	type Problem = components['schemas']['Problem'];
	const L = t.transfer;

	function problemText(p: Problem | undefined) {
		if (isHttpsRequired(p)) return t.errors.httpsRequired;
		if (p?.status === 413) return L.fileProblems.tooLarge;
		const errors = p?.errors ?? [];
		if (!errors.length) return t.errors.unknown;
		const more = errors.length > 3 ? ` ${L.moreErrors(errors.length - 3)}` : '';
		return `${L.invalidFile} ${errors
			.slice(0, 3)
			.map((e) => (e.field ? `${e.field}: ${e.message}` : e.message))
			.join('; ')}${more}`;
	}

	// ---- export ----
	let secrets = $state(false);
	let confirmOpen = $state(false);
	let exporting = $state(false);
	let exportError = $state('');

	async function download() {
		exporting = true;
		exportError = '';
		try {
			const { data, error, response } = await api.GET('/export', {
				params: { query: { secrets } },
				parseAs: 'blob'
			});
			if (!data) {
				exportError = problemText(error);
				return;
			}
			const a = document.createElement('a');
			a.href = URL.createObjectURL(data);
			a.download =
				/filename="([^"]+)"/.exec(response.headers.get('Content-Disposition') ?? '')?.[1] ??
				'noct-export.json';
			a.click();
			setTimeout(() => URL.revokeObjectURL(a.href), 60_000); // after the download has started
		} catch {
			exportError = t.errors.network;
		} finally {
			exporting = false;
			confirmOpen = false;
		}
	}

	// ---- import ----
	let input = $state<HTMLInputElement | null>(null);
	let file = $state.raw<Configuration | null>(null);
	let result = $state.raw<Result | null>(null); // of the dry run, then of the import
	let resultEl = $state<HTMLElement | null>(null);
	let busy = $state<'check' | 'import' | null>(null);
	let importError = $state('');
	const lost = $derived(result?.failed.filter((f) => f.reason === 'needs_secrets') ?? []);
	const invalid = $derived(result?.failed.filter((f) => f.reason !== 'needs_secrets') ?? []);
	const nothing = $derived(!result || result.created.monitors + result.created.notifications === 0);

	async function send(body: Configuration, dryRun: boolean) {
		busy = dryRun ? 'check' : 'import';
		importError = '';
		try {
			const { data, error } = await api.POST('/import', { params: { query: { dryRun } }, body });
			if (body !== file) return; // another file was chosen meanwhile
			if (data) result = data;
			else importError = problemText(error);
		} catch {
			importError = t.errors.network;
		} finally {
			busy = null;
		}
	}

	async function choose() {
		file = result = null;
		importError = '';
		const chosen = input?.files?.[0];
		if (!chosen) return;
		if (chosen.size > maxFileBytes) {
			importError = L.fileProblems.tooLarge;
			return;
		}
		const parsed = parseConfiguration(await chosen.text().catch(() => ''));
		if (chosen !== input?.files?.[0]) return; // another file was chosen meanwhile
		if ('problem' in parsed) {
			importError = L.fileProblems[parsed.problem];
			return;
		}
		file = parsed.file;
		await send(parsed.file, true);
	}

	function clearInput() {
		file = null;
		if (input) input.value = '';
	}

	async function runImport() {
		if (!file) return;
		await send(file, false);
		if (importError) return;
		clearInput();
		await tick();
		resultEl?.focus(); // the button that had the focus is gone
	}

	function cancel() {
		clearInput();
		result = null;
		importError = '';
		input?.focus();
	}
</script>

{#snippet kind(k: components['schemas']['ImportKind'])}
	<span class="text-muted-foreground">{L.kinds[k]}</span>
{/snippet}

{#snippet group(title: string, count: number, body: Snippet)}
	{#if count}
		<div class="grid gap-1.5">
			<h4 class="flex items-start gap-1.5 text-sm font-medium">
				<TriangleAlert class="mt-0.5 size-4 shrink-0 text-status-pending" aria-hidden="true" />
				{title}
			</h4>
			<ul class="grid gap-2 text-sm wrap-anywhere">{@render body()}</ul>
		</div>
	{/if}
{/snippet}

{#snippet report(r: Result)}
	<div
		bind:this={resultEl}
		tabindex="-1"
		role="group"
		aria-labelledby="import-result"
		class="grid gap-4 rounded-lg border p-3 outline-none focus-visible:ring-3 focus-visible:ring-ring/50 sm:p-4"
	>
		<div class="grid gap-1 text-sm">
			<h3 id="import-result" class="font-semibold">{r.dryRun ? L.summary : L.done}</h3>
			<p>
				{(r.dryRun ? L.willCreate : L.created)(r.created.monitors, r.created.notifications)}
			</p>
			{#if r.skipped.length}<p class="text-muted-foreground">
					{(r.dryRun ? L.willSkip : L.skipped)(r.skipped.length)}
				</p>{/if}
			{#if r.dryRun && r.created.monitors}<p class="text-muted-foreground">{L.starts}</p>{/if}
		</div>

		{#snippet failures(items: Result['failed'])}
			{#each items as f, i (i)}
				<li>
					<span class="font-medium">{f.name}</span>
					{@render kind(f.kind)}
					<p class="text-muted-foreground">
						{L.reasons[f.reason]}
						{f.reason === 'needs_secrets'
							? f.errors.map((e) => e.field).join(', ')
							: f.errors.map((e) => `${e.field}: ${e.message}`).join('; ')}
					</p>
				</li>
			{/each}
		{/snippet}

		{#snippet needs()}
			{#each r.needsSecrets as n, i (i)}
				<li>
					{#if n.id === null}
						<span class="font-medium">{n.name}</span>
					{:else}
						<a
							class="font-medium text-primary underline underline-offset-4"
							href={n.kind === 'monitor'
								? resolve('/monitors/[id]/edit', { id: String(n.id) })
								: resolve('/notifications')}
						>
							{n.name}
						</a>
					{/if}
					{@render kind(n.kind)}
					<p class="text-muted-foreground">
						{#each n.fields as field, j (field)}{j
								? ', '
								: ''}{#if field === 'pushToken'}{L.newPushUrl}{:else}<code
									class="font-mono text-xs"
								>
									{field}
								</code>{/if}{/each}
					</p>
				</li>
			{/each}
		{/snippet}

		{#snippet unlinked()}
			{#each r.unlinked as u, i (i)}
				<li>
					<span class="font-medium">{u.monitor}</span>
					<span class="text-muted-foreground">
						→ {u.channel.name} ({t.notify.types[u.channel.type]})
					</span>
				</li>
			{/each}
		{/snippet}
		{#if r.failed.length + r.needsSecrets.length + r.unlinked.length}
			<!-- The buttons below stay in view with hundreds of items. -->
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div
				tabindex="0"
				role="region"
				aria-label={L.details}
				class="grid max-h-[50svh] gap-4 overflow-y-auto rounded-md border p-3 outline-none focus-visible:ring-3 focus-visible:ring-ring/50"
			>
				{#snippet lostItems()}{@render failures(lost)}{/snippet}
				{@render group(L.notImported(lost.length), lost.length, lostItems)}
				{#snippet invalidItems()}{@render failures(invalid)}{/snippet}
				{@render group(
					(r.dryRun ? L.willFail : L.failed)(invalid.length),
					invalid.length,
					invalidItems
				)}
				{@render group(L.needsSecrets(r.needsSecrets.length), r.needsSecrets.length, needs)}
				{@render group(L.unlinked, r.unlinked.length, unlinked)}
			</div>
		{/if}

		<div class="flex flex-wrap gap-2">
			{#if r.dryRun}
				<Button disabled={!!busy || nothing} onclick={runImport}>
					<Upload />{nothing ? L.nothing : L.import}
				</Button>
				<Button variant="outline" disabled={!!busy} onclick={cancel}>{t.monitor.cancel}</Button>
			{:else}
				<Button variant="outline" onclick={cancel}>{t.close}</Button>
			{/if}
		</div>
	</div>
{/snippet}

<FormSection title={L.title} description={L.hint}>
	<div class="grid gap-6">
		<div class="grid gap-3">
			<h3 class="text-sm font-semibold">{L.exportTitle}</h3>
			<div class="flex items-start gap-2">
				<Checkbox
					id="export-secrets"
					class="mt-0.5"
					bind:checked={secrets}
					aria-describedby="export-secrets-hint"
				/>
				<div class="grid gap-1">
					<Label for="export-secrets" class="leading-5 font-normal">{L.includeSecrets}</Label>
					<p id="export-secrets-hint" class="text-xs text-muted-foreground">
						{secrets ? L.withSecrets : L.withoutSecrets}
					</p>
				</div>
			</div>
			<Button
				variant="outline"
				class="justify-self-start"
				disabled={exporting}
				onclick={() => {
					exportError = '';
					if (secrets) confirmOpen = true;
					else void download();
				}}
			>
				<Download />{L.export}
			</Button>
			{#if exportError}<p role="alert" class="text-sm wrap-anywhere text-destructive">
					{exportError}
				</p>{/if}
		</div>

		<div class="grid gap-3 border-t pt-6">
			<div class="grid gap-2">
				<h3 class="text-sm font-semibold">
					<Label for="import-file" class="font-semibold">{L.importTitle}</Label>
				</h3>
				<Input
					id="import-file"
					type="file"
					accept=".json,application/json"
					bind:ref={input}
					onchange={choose}
					disabled={busy === 'import'}
					aria-invalid={!!importError}
					aria-describedby="import-hint"
				/>
				<p id="import-hint" class="text-xs text-muted-foreground">{L.importHint}</p>
			</div>
			{#if importError}<p role="alert" class="text-sm wrap-anywhere text-destructive">
					{importError}
				</p>{/if}
			<p class="sr-only" role="status">
				{#if busy}{L.busy}{:else if result}{result.dryRun ? L.summary : L.done}{/if}
			</p>

			{#if result}{@render report(result)}{/if}
		</div>
	</div>
</FormSection>

<Dialog.Root bind:open={confirmOpen}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{L.confirmTitle}</Dialog.Title>
			<Dialog.Description>{L.confirmBody}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (confirmOpen = false)}>{t.monitor.cancel}</Button>
			<Button disabled={exporting} onclick={download}>{L.confirmExport}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
