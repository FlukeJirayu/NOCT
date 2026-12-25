<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import Plus from '@lucide/svelte/icons/plus';
	import X from '@lucide/svelte/icons/x';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import FormSection from '#lib/components/form-section.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { locale, t } from '#lib/strings.js';

	let { page }: { page: components['schemas']['StatusPage'] } = $props();
	const L = t.statusPage;
	const MAX = 100;

	const f = $state(untrack(() => structuredClone($state.snapshot(page))));
	let published = $state(untrack(() => page.enabled)); // as saved
	let chosen = $state('');
	let errors = $state<Record<string, string>>({}); // by the API's field name, and 'form'
	let busy = $state(false);
	let saved = $state(false);

	const names = $derived(new Map(monitors.items.map((m) => [m.id, m.name])));
	const free = $derived(
		monitors.items
			.filter((m) => !f.entries.some((e) => e.monitorId === m.id))
			.toSorted((a, b) => a.name.localeCompare(b.name, locale))
	);
	const nameOf = (id: number) => names.get(id) ?? `#${id}`;

	// The display name stays empty: the name of a monitor can say what visitors must not know.
	function add() {
		f.entries.push({ monitorId: Number(chosen), displayName: '', group: '' });
		chosen = '';
		errors = {};
	}

	function move(from: number, to: number) {
		f.entries.splice(to, 0, ...f.entries.splice(from, 1));
		errors = {}; // they name the old positions
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (busy) return;
		saved = false;
		errors = {};
		if (!f.title.trim()) errors.title = L.needTitle;
		f.entries.forEach((x, i) => {
			if (!x.displayName.trim()) errors[`entries.${i}.displayName`] = L.needName;
		});
		if (Object.keys(errors).length) {
			errors.form = L.fix;
			return;
		}
		busy = true;
		try {
			const { data, error } = await api.PUT('/status-page', { body: $state.snapshot(f) });
			if (data) {
				Object.assign(f, data);
				published = data.enabled;
				saved = true;
				return;
			}
			for (const x of error.errors ?? [])
				errors[x.field] = x.field.endsWith('.monitorId')
					? L.gone
					: `${t.monitor.invalid}: ${x.message}`;
			errors.form = error.errors?.length ? L.fix : (error.detail ?? error.title);
		} catch {
			errors = { form: t.errors.network };
		} finally {
			busy = false;
		}
	}
</script>

{#snippet problem(key: string)}
	{#if errors[key]}
		<p id="sp-{key}-error" class="text-sm wrap-anywhere text-destructive">{errors[key]}</p>
	{/if}
{/snippet}

<form class="grid grid-cols-1 gap-4" onsubmit={save} novalidate>
	<FormSection title={L.publish}>
		<div class="grid gap-4">
			<div class="flex items-start gap-2.5">
				<Checkbox
					id="sp-enabled"
					class="mt-0.5"
					bind:checked={f.enabled}
					aria-describedby="sp-enabled-hint"
				/>
				<div class="grid gap-1">
					<Label for="sp-enabled" class="leading-5">{L.enabled}</Label>
					<p id="sp-enabled-hint" class="text-sm text-muted-foreground">{L.enabledHint}</p>
				</div>
			</div>
			<div class="flex items-start gap-2.5">
				<Checkbox id="sp-searchable" class="mt-0.5" bind:checked={f.searchable} />
				<Label for="sp-searchable" class="leading-5">{L.searchable}</Label>
			</div>
			{#if published}
				<!-- Not a page of this app, so not a route: the server answers it. -->
				<Button
					variant="outline"
					class="justify-self-start"
					href="{resolve('/')}status"
					target="_blank"
					rel="external"
				>
					<ExternalLink />{L.open}
				</Button>
			{/if}
		</div>
	</FormSection>

	<FormSection title={L.text}>
		<div class="grid gap-4">
			<div class="grid gap-2">
				<Label for="sp-title">{L.heading}</Label>
				<Input
					id="sp-title"
					autocomplete="off"
					maxlength={100}
					bind:value={f.title}
					placeholder={L.headingPlaceholder}
					aria-invalid={!!errors.title}
					aria-describedby="sp-title-error"
				/>
				{@render problem('title')}
			</div>
			<div class="grid gap-2">
				<Label for="sp-description">{L.description}</Label>
				<Textarea
					id="sp-description"
					maxlength={500}
					bind:value={f.description}
					aria-describedby="sp-description-error"
				/>
				{@render problem('description')}
			</div>
		</div>
	</FormSection>

	<FormSection title={L.services} description={L.servicesHint}>
		<div class="grid gap-4">
			{#if f.entries.length}
				<ol class="divide-y rounded-lg border">
					{#each f.entries as entry, i (entry.monitorId)}
						{const name = $derived(nameOf(entry.monitorId))}
						{const at = $derived(`entries.${i}`)}
						<li class="grid grid-cols-1 gap-3 p-4">
							<div class="flex items-start gap-2">
								<p class="min-w-0 flex-1 py-1 text-sm wrap-anywhere text-muted-foreground">
									{L.monitor(name)}
								</p>
								<div class="flex shrink-0 gap-0.5">
									<Button
										variant="ghost"
										size="icon-sm"
										disabled={i === 0}
										aria-label={L.up(name)}
										title={L.up(name)}
										onclick={() => move(i, i - 1)}
									>
										<ArrowUp />
									</Button>
									<Button
										variant="ghost"
										size="icon-sm"
										disabled={i === f.entries.length - 1}
										aria-label={L.down(name)}
										title={L.down(name)}
										onclick={() => move(i, i + 1)}
									>
										<ArrowDown />
									</Button>
									<Button
										variant="ghost"
										size="icon-sm"
										aria-label={L.remove(name)}
										title={L.remove(name)}
										onclick={() => {
											f.entries.splice(i, 1);
											errors = {};
										}}
									>
										<X />
									</Button>
								</div>
							</div>
							{@render problem(`${at}.monitorId`)}
							<div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
								<div class="grid content-start gap-2">
									<Label for="sp-name-{entry.monitorId}">{L.displayName}</Label>
									<Input
										id="sp-name-{entry.monitorId}"
										autocomplete="off"
										maxlength={100}
										bind:value={entry.displayName}
										placeholder={L.displayNamePlaceholder}
										aria-invalid={!!errors[`${at}.displayName`]}
										aria-describedby="sp-{at}.displayName-error"
									/>
									{@render problem(`${at}.displayName`)}
								</div>
								<div class="grid content-start gap-2">
									<Label for="sp-group-{entry.monitorId}">{L.group}</Label>
									<Input
										id="sp-group-{entry.monitorId}"
										autocomplete="off"
										maxlength={100}
										bind:value={entry.group}
									/>
									{@render problem(`${at}.group`)}
								</div>
							</div>
						</li>
					{/each}
				</ol>
			{:else}
				<p class="rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground">
					{L.empty}
				</p>
			{/if}
			{#if f.entries.length >= MAX}
				<p class="text-sm text-muted-foreground">{L.full}</p>
			{:else}
				<div class="grid gap-2">
					<Label for="sp-add">{L.add}</Label>
					<div class="flex gap-2">
						<div class="min-w-0 flex-1">
							<NativeSelect.Root id="sp-add" class="w-full" bind:value={chosen}>
								<NativeSelect.Option value="">{L.choose}</NativeSelect.Option>
								{#each free as m (m.id)}
									<NativeSelect.Option value={String(m.id)}>{m.name}</NativeSelect.Option>
								{/each}
							</NativeSelect.Root>
						</div>
						<Button variant="outline" disabled={!chosen} onclick={add}>
							<Plus />{L.addButton}
						</Button>
					</div>
				</div>
			{/if}
		</div>
	</FormSection>

	<div class="flex flex-wrap items-center gap-3">
		<Button type="submit" aria-disabled={busy}>{busy ? L.saving : L.save}</Button>
		<p role="status" class="text-sm text-muted-foreground">{saved ? L.saved : ''}</p>
		{#if errors.form}
			<p role="alert" class="text-sm wrap-anywhere text-destructive">{errors.form}</p>
		{/if}
	</div>
</form>
