<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import ContainerPicker from '#lib/components/container-picker.svelte';
	import FormSection from '#lib/components/form-section.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { resolve } from '$app/paths';
	import { tick } from 'svelte';
	import {
		applyPreset,
		formField,
		labelProblem,
		metricPresets,
		pathProblem,
		toInput,
		withType,
		type FormState,
		type MonitorInput
	} from '#lib/monitor-form.js';
	import type { components } from '#lib/api/schema.js';
	import { api } from '#lib/api/client.js';
	import { copyText } from '#lib/clipboard.js';
	import { t } from '#lib/strings.js';

	type Problem = components['schemas']['Problem'];
	type Props = {
		title: string;
		initial: FormState;
		channels: components['schemas']['Notification'][];
		lockType?: boolean;
		pushUrl?: string;
		// Returns the 422/other problem on failure, null on success.
		// replaceIds: monitors the user chose to delete once the new one exists.
		onsave: (input: MonitorInput, replaceIds: number[]) => Promise<Problem | null>;
		oncancel: () => void;
	};
	let { title, initial, channels, lockType = false, pushUrl, onsave, oncancel }: Props = $props();
	let copied = $state<boolean | 'manual'>(false);
	let pushField = $state<HTMLInputElement | null>(null);
	const types = [
		'http',
		'tcp',
		'ping',
		'dns',
		'push',
		'docker',
		'memory',
		'disk',
		'metric'
	] as const;
	const exporters = [...new Set(metricPresets.map((p) => p.exporter))];
	const recordTypes = ['A', 'AAAA', 'CNAME', 'MX', 'TXT', 'NS'] as const;

	async function copy() {
		if (!pushUrl) return;
		copied = (await copyText(pushUrl, pushField)) || 'manual';
	}

	// svelte-ignore state_referenced_locally (the form edits a copy; later prop changes are not wanted)
	let f = $state<FormState>({ ...initial });
	// A new group can take over from the monitors that check just one of its containers.
	let summaries = $state<components['schemas']['MonitorSummary'][]>([]);
	let replace = $state(false);
	$effect(() => {
		if (f.type !== 'docker' || lockType) return;
		void api.GET('/monitors').then(({ data }) => {
			summaries = data?.items ?? [];
		});
	});
	const replaceable = $derived(
		f.type === 'docker' && f.containers.length > 1
			? summaries.filter(
					(m) => m.type === 'docker' && f.containers.some((c) => m.target === `container ${c}`)
				)
			: []
	);
	let errors = $state<Partial<Record<keyof FormState | 'form', string>>>({});
	let busy = $state(false);
	const L = t.monitor.fields;

	// What to show for a 422 error. A metric or disk field says what it expects; the rest show
	// the server's text.
	function errorText(key: keyof typeof errors, message: string) {
		const own: Partial<Record<typeof key, string>> = t.monitor.metricErrors;
		if (f.type === 'metric' && own[key]) return own[key];
		if (f.type === 'disk') {
			const bad = key === 'path' && pathProblem(f.path);
			if (bad) return t.monitor.diskErrors.path[bad];
			if (key === 'threshold') return t.monitor.diskErrors.threshold;
		}
		return key === 'form' ? message : `${t.monitor.invalid}: ${message}`;
	}

	// A long form can hide the error, above all on a phone; focus scrolls it into view.
	async function submit(e: SubmitEvent & { currentTarget: HTMLFormElement }) {
		e.preventDefault();
		const form = e.currentTarget; // null after the first await
		await save();
		await tick();
		form.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus();
	}

	async function save() {
		const bad = f.type === 'metric' && labelProblem(f.labels);
		if (bad) {
			errors = { labels: t.monitor.labelErrors[bad.kind](bad.at) };
			return;
		}
		busy = true;
		try {
			const p = await onsave(toInput(f), replace ? replaceable.map((m) => m.id) : []);
			errors = {};
			if (p) {
				for (const err of p.errors ?? []) {
					const key = formField(err.field);
					errors[key] ??= errorText(key, err.message);
				}
				if (!p.errors?.length) errors.form = p.title;
			}
		} catch {
			errors = { form: t.errors.network };
		} finally {
			busy = false;
		}
	}
</script>

{#snippet err(key: keyof FormState)}
	{#if errors[key]}<p id="{key}-error" class="text-sm wrap-anywhere text-destructive">
			{errors[key]}
		</p>{/if}
{/snippet}

{#snippet num(
	key:
		| 'intervalSeconds'
		| 'timeoutSeconds'
		| 'retries'
		| 'resendEveryChecks'
		| 'maxRedirects'
		| 'port'
		| 'threshold'
		| 'packets',
	label: string,
	step?: 'any',
	hint?: string // id of a hint shown elsewhere
)}
	<div class="grid gap-2">
		<Label for={key}>{label}</Label>
		<Input
			id={key}
			type="number"
			{step}
			bind:value={f[key]}
			aria-invalid={!!errors[key]}
			aria-describedby={[hint, errors[key] && `${key}-error`].filter(Boolean).join(' ') ||
				undefined}
		/>
		{@render err(key)}
	</div>
{/snippet}

{#snippet check(
	key: 'invertKeyword' | 'ignoreTls' | 'certExpiryAlert' | 'domainExpiryAlert' | 'upsideDown',
	label: string,
	hint?: string // id of a hint shown elsewhere
)}
	<div class="flex items-center gap-2">
		<Checkbox id={key} bind:checked={f[key]} aria-describedby={hint} />
		<Label for={key} class="font-normal">{label}</Label>
	</div>
{/snippet}

<main class="page">
	<PageHeader {title} />
	<form onsubmit={submit} novalidate class="flex flex-col gap-4">
		{#if errors.form}<p role="alert" class="panel px-4 py-3 text-sm text-destructive">
				{errors.form}
			</p>{/if}

		<FormSection title={t.monitor.sections.basic}>
			<div class="grid gap-4">
				<div class="grid gap-2">
					<Label for="name">{L.name}</Label>
					<Input
						id="name"
						bind:value={f.name}
						required
						aria-invalid={!!errors.name}
						aria-describedby={errors.name ? 'name-error' : undefined}
					/>
					{@render err('name')}
				</div>
				<div class="grid gap-2">
					<Label for="type">{L.type}</Label>
					<NativeSelect.Root
						id="type"
						bind:value={f.type}
						onchange={(e: Event & { currentTarget: HTMLSelectElement }) => {
							f = withType(f, e.currentTarget.value as FormState['type']);
							errors = {}; // the types share fields, but not their rules
						}}
						disabled={lockType}
						aria-describedby={lockType ? 'type-hint' : undefined}
					>
						{#each types as ty (ty)}<NativeSelect.Option value={ty}>
								{t.monitor.types[ty]}
							</NativeSelect.Option>{/each}
					</NativeSelect.Root>
					{#if lockType}<p id="type-hint" class="text-xs text-muted-foreground">
							{L.typeLocked}
						</p>{/if}
				</div>
				{#if f.type === 'http'}
					<div class="grid gap-2">
						<Label for="url">{L.url}</Label>
						<Input
							id="url"
							type="url"
							bind:value={f.url}
							required
							aria-invalid={!!errors.url}
							aria-describedby={errors.url ? 'url-error' : undefined}
						/>
						{@render err('url')}
					</div>
				{:else if f.type === 'docker'}
					<div class="grid gap-2">
						<Label for="containers">{L.containers}</Label>
						<ContainerPicker
							bind:selected={f.containers}
							invalid={!!errors.containers}
							describedby="containers-hint{errors.containers ? ' containers-error' : ''}"
						/>
						<p id="containers-hint" class="text-xs text-muted-foreground">{L.containersHint}</p>
						{@render err('containers')}
						{#if replaceable.length}
							<div class="grid gap-1 rounded-md border p-3">
								<div class="flex items-center gap-2">
									<Checkbox id="replace" bind:checked={replace} aria-describedby="replace-hint" />
									<Label for="replace" class="font-normal">
										{t.containers.replace(replaceable.length)}
									</Label>
								</div>
								<p id="replace-hint" class="text-xs text-muted-foreground">
									{t.containers.replaceHint}
								</p>
							</div>
						{/if}
					</div>
				{:else if f.type === 'memory'}
					<div class="grid gap-2">
						<Label for="memoryOf">{L.memoryOf}</Label>
						<NativeSelect.Root id="memoryOf" bind:value={f.memoryOf}>
							<NativeSelect.Option value="host">{L.memoryHost}</NativeSelect.Option>
							<NativeSelect.Option value="containers">{L.memoryContainers}</NativeSelect.Option>
						</NativeSelect.Root>
					</div>
					{#if f.memoryOf === 'containers'}
						<div class="grid gap-2">
							<Label for="containers">{L.containers}</Label>
							<ContainerPicker
								bind:selected={f.containers}
								invalid={!!errors.containers}
								describedby="containers-hint{errors.containers ? ' containers-error' : ''}"
							/>
							<p id="containers-hint" class="text-xs text-muted-foreground">
								{L.memoryContainersHint}
							</p>
							{@render err('containers')}
						</div>
					{/if}
					<div class="grid gap-2">
						<div class="grid grid-cols-2 gap-4">
							{@render num('threshold', L.threshold, undefined, 'threshold-hint')}
							<div class="grid content-start gap-2">
								<Label for="unit">{L.unit}</Label>
								<NativeSelect.Root id="unit" bind:value={f.unit} aria-describedby="threshold-hint">
									<NativeSelect.Option value="percent">%</NativeSelect.Option>
									<NativeSelect.Option value="mb">MB</NativeSelect.Option>
								</NativeSelect.Root>
							</div>
						</div>
						<p id="threshold-hint" class="text-xs text-muted-foreground">
							{f.unit === 'mb'
								? L.thresholdMbHint
								: f.memoryOf === 'host'
									? L.thresholdHostHint
									: L.thresholdLimitHint}
						</p>
					</div>
				{:else if f.type === 'disk'}
					<div class="grid gap-2">
						<Label for="path">{L.path}</Label>
						<Input
							id="path"
							bind:value={f.path}
							required
							autocapitalize="off"
							spellcheck="false"
							class="font-mono"
							aria-invalid={!!errors.path}
							aria-describedby="path-hint{errors.path ? ' path-error' : ''}"
						/>
						<p id="path-hint" class="text-xs text-muted-foreground">{L.pathHint}</p>
						{@render err('path')}
					</div>
					<div class="grid gap-2">
						{@render num('threshold', L.diskThreshold, undefined, 'threshold-hint')}
						<p id="threshold-hint" class="text-xs text-muted-foreground">{L.diskThresholdHint}</p>
					</div>
				{:else if f.type === 'metric'}
					{#if !lockType}
						<div class="grid gap-2">
							<Label for="preset">{L.preset}</Label>
							<NativeSelect.Root
								id="preset"
								class="max-w-full"
								aria-describedby="preset-hint"
								onchange={(e: Event & { currentTarget: HTMLSelectElement }) =>
									(f = applyPreset(f, e.currentTarget.value))}
							>
								<NativeSelect.Option value="">{L.presetNone}</NativeSelect.Option>
								{#each exporters as exporter (exporter)}
									<NativeSelect.OptGroup label={exporter}>
										{#each metricPresets.filter((p) => p.exporter === exporter) as p (p.id)}
											<NativeSelect.Option value={p.id}>
												{t.monitor.presets[p.kind]}
											</NativeSelect.Option>
										{/each}
									</NativeSelect.OptGroup>
								{/each}
							</NativeSelect.Root>
							<p id="preset-hint" class="text-xs text-muted-foreground">{L.presetHint}</p>
						</div>
					{/if}
					<div class="grid gap-2">
						<Label for="url">{L.exporterUrl}</Label>
						<Input
							id="url"
							type="url"
							bind:value={f.url}
							required
							aria-invalid={!!errors.url}
							aria-describedby="url-hint{errors.url ? ' url-error' : ''}"
						/>
						<p id="url-hint" class="text-xs text-muted-foreground">{L.exporterUrlHint}</p>
						{@render err('url')}
					</div>
					<div class="grid gap-2">
						<Label for="metric">{L.metric}</Label>
						<Input
							id="metric"
							bind:value={f.metric}
							required
							autocapitalize="off"
							spellcheck="false"
							class="font-mono"
							aria-invalid={!!errors.metric}
							aria-describedby={errors.metric ? 'metric-error' : undefined}
						/>
						{@render err('metric')}
					</div>
					<div class="grid gap-2">
						<Label for="labels">{L.labels}</Label>
						<Textarea
							id="labels"
							bind:value={f.labels}
							rows={2}
							autocapitalize="off"
							spellcheck="false"
							class="font-mono"
							aria-invalid={!!errors.labels}
							aria-describedby="labels-hint{errors.labels ? ' labels-error' : ''}"
						/>
						<p id="labels-hint" class="text-xs text-muted-foreground">{L.labelsHint}</p>
						{@render err('labels')}
					</div>
					<div class="grid gap-2">
						<div class="grid grid-cols-2 gap-4">
							<div class="grid content-start gap-2">
								<Label for="op">{L.op}</Label>
								<NativeSelect.Root
									id="op"
									class="w-full"
									bind:value={f.op}
									aria-invalid={!!errors.op}
									aria-describedby="threshold-hint{errors.op ? ' op-error' : ''}"
								>
									{#each ['gt', 'lt'] as const as op (op)}
										<NativeSelect.Option value={op}>{L.ops[op]}</NativeSelect.Option>
									{/each}
								</NativeSelect.Root>
								{@render err('op')}
							</div>
							{@render num('threshold', L.limit, 'any', 'threshold-hint')}
						</div>
						<p id="threshold-hint" class="text-xs text-muted-foreground">{L.limitHint}</p>
					</div>
					<div class="grid gap-2">
						<Label for="aggregate">{L.aggregate}</Label>
						<NativeSelect.Root
							id="aggregate"
							bind:value={f.aggregate}
							aria-invalid={!!errors.aggregate}
							aria-describedby="aggregate-hint{errors.aggregate ? ' aggregate-error' : ''}"
						>
							{#each ['max', 'min', 'sum', 'avg'] as const as a (a)}
								<NativeSelect.Option value={a}>{L.aggregates[a]}</NativeSelect.Option>
							{/each}
						</NativeSelect.Root>
						<p id="aggregate-hint" class="text-xs text-muted-foreground">{L.aggregateHint}</p>
						{@render err('aggregate')}
					</div>
					<p class="text-xs text-muted-foreground">{L.metricHint}</p>
				{:else if f.type === 'push'}
					<div class="grid gap-2 rounded-md border bg-muted/40 p-3">
						{#if pushUrl}
							<Label for="push-url">{t.monitor.push.url}</Label>
							<div class="flex gap-2">
								<Input
									id="push-url"
									bind:ref={pushField}
									value={pushUrl}
									readonly
									class="font-mono text-xs"
								/>
								<Button type="button" variant="outline" onclick={copy}>
									{copied === true ? t.monitor.push.copied : t.monitor.push.copy}
								</Button>
							</div>
							{#if copied === 'manual'}<p class="text-xs font-medium">{t.copyManual}</p>{/if}
						{:else}
							<p class="text-sm font-medium">{t.monitor.push.afterSave}</p>
						{/if}
						<p class="text-xs text-muted-foreground">{t.monitor.push.hint}</p>
					</div>
				{:else}
					<div class="grid gap-4 sm:grid-cols-[1fr_8rem]">
						<div class="grid gap-2">
							<Label for="host">{L.host}</Label>
							<Input
								id="host"
								bind:value={f.host}
								required
								placeholder={f.type === 'dns' ? 'example.com' : '192.168.1.10'}
								aria-invalid={!!errors.host}
								aria-describedby="host-hint{errors.host ? ' host-error' : ''}"
							/>
							<p id="host-hint" class="text-xs text-muted-foreground">{L.hostHint}</p>
							{@render err('host')}
						</div>
						{#if f.type === 'tcp'}{@render num('port', L.port)}{/if}
						{#if f.type === 'ping'}{@render num('packets', L.packets)}{/if}
						{#if f.type === 'dns'}
							<div class="grid content-start gap-2">
								<Label for="recordType">{L.recordType}</Label>
								<NativeSelect.Root id="recordType" bind:value={f.recordType}>
									{#each recordTypes as rt (rt)}<NativeSelect.Option value={rt}>
											{rt}
										</NativeSelect.Option>{/each}
								</NativeSelect.Root>
							</div>
						{/if}
					</div>
					{#if f.type === 'dns'}
						<div class="grid gap-4 sm:grid-cols-2">
							<div class="grid content-start gap-2">
								<Label for="resolver">{L.resolver}</Label>
								<Input
									id="resolver"
									bind:value={f.resolver}
									placeholder="1.1.1.1:53"
									aria-invalid={!!errors.resolver}
									aria-describedby="resolver-hint"
								/>
								<p id="resolver-hint" class="text-xs text-muted-foreground">{L.resolverHint}</p>
								{@render err('resolver')}
							</div>
							<div class="grid content-start gap-2">
								<Label for="expectedValue">{L.expectedValue}</Label>
								<Input
									id="expectedValue"
									bind:value={f.expectedValue}
									aria-describedby="expected-hint"
								/>
								<p id="expected-hint" class="text-xs text-muted-foreground">{L.expectedHint}</p>
							</div>
						</div>
					{/if}
				{/if}
				<div class="grid gap-2">
					<Label for="tags">{L.tags}</Label>
					<Input id="tags" bind:value={f.tags} aria-describedby="tags-hint" />
					<p id="tags-hint" class="text-xs text-muted-foreground">{L.tagsHint}</p>
					{@render err('tags')}
				</div>
			</div>
		</FormSection>

		<FormSection title={t.monitor.sections.check}>
			<div class="grid gap-4 sm:grid-cols-2">
				{@render num('intervalSeconds', f.type === 'push' ? L.pushInterval : L.intervalSeconds)}
				<div class="grid gap-2">
					<Label for="retryIntervalSeconds">{L.retryIntervalSeconds}</Label>
					<Input
						id="retryIntervalSeconds"
						type="number"
						bind:value={f.retryIntervalSeconds}
						placeholder={L.retryHint}
						aria-invalid={!!errors.retryIntervalSeconds}
					/>
					{@render err('retryIntervalSeconds')}
				</div>
				{#if f.type !== 'push'}{@render num('timeoutSeconds', L.timeoutSeconds)}{/if}
				{@render num('retries', L.retries)}
				{@render num('resendEveryChecks', L.resendEveryChecks)}
				<div class="self-end pb-2">{@render check('upsideDown', L.upsideDown)}</div>
			</div>
		</FormSection>

		{#if f.type === 'http'}
			<FormSection title={t.monitor.sections.http}>
				<div class="grid gap-4">
					<div class="grid gap-4 sm:grid-cols-2">
						<div class="grid gap-2">
							<Label for="method">{L.method}</Label>
							<NativeSelect.Root id="method" bind:value={f.method}>
								<NativeSelect.Option value="GET">GET</NativeSelect.Option>
								<NativeSelect.Option value="HEAD">HEAD</NativeSelect.Option>
								<NativeSelect.Option value="POST">POST</NativeSelect.Option>
							</NativeSelect.Root>
						</div>
						{@render num('maxRedirects', L.maxRedirects)}
					</div>
					{#if f.method === 'POST'}
						<div class="grid gap-2">
							<Label for="body">{L.body}</Label>
							<Textarea id="body" bind:value={f.body} rows={3} class="font-mono" />
							{@render err('body')}
						</div>
					{/if}
					<div class="grid gap-2">
						<Label for="headers">{L.headers}</Label>
						<Textarea
							id="headers"
							bind:value={f.headers}
							rows={2}
							class="font-mono"
							aria-describedby="headers-hint"
						/>
						<p id="headers-hint" class="text-xs text-muted-foreground">{L.headersHint}</p>
						{@render err('headers')}
					</div>
					<div class="grid gap-2">
						<Label for="acceptedStatusCodes">{L.acceptedStatusCodes}</Label>
						<Input
							id="acceptedStatusCodes"
							bind:value={f.acceptedStatusCodes}
							aria-describedby="accepted-hint"
							aria-invalid={!!errors.acceptedStatusCodes}
						/>
						<p id="accepted-hint" class="text-xs text-muted-foreground">{L.acceptedHint}</p>
						{@render err('acceptedStatusCodes')}
					</div>
					<div class="grid gap-2">
						<Label for="keyword">{L.keyword}</Label>
						<Input id="keyword" bind:value={f.keyword} aria-invalid={!!errors.keyword} />
						{@render err('keyword')}
					</div>
					{@render check('invertKeyword', L.invertKeyword)}
					{@render check('ignoreTls', L.ignoreTls)}
					{@render check('certExpiryAlert', L.certExpiryAlert)}
					<div class="grid gap-1">
						{@render check('domainExpiryAlert', L.domainExpiryAlert, 'domain-hint')}
						<p id="domain-hint" class="text-xs text-muted-foreground">{L.domainExpiryHint}</p>
					</div>
				</div>
			</FormSection>
		{/if}

		<FormSection title={t.monitor.sections.notify}>
			<div class="grid gap-3">
				{#each channels as c (c.id)}
					<div class="flex items-center gap-2">
						<Checkbox
							id="channel-{c.id}"
							checked={f.notificationIds.includes(c.id)}
							onCheckedChange={(on) =>
								(f.notificationIds = on
									? [...f.notificationIds, c.id]
									: f.notificationIds.filter((x) => x !== c.id))}
						/>
						<Label for="channel-{c.id}" class="font-normal">{c.name}</Label>
					</div>
				{:else}
					<p class="text-sm text-muted-foreground">
						{t.monitor.noChannels} ·
						<a href={resolve('/notifications')} class="underline">{t.monitor.addChannel}</a>
					</p>
				{/each}
				{@render err('notificationIds')}
			</div>
		</FormSection>

		<div class="grid px-4 pt-2 sm:px-4.5 xl:grid-cols-[15rem_minmax(0,40rem)] xl:gap-10">
			<div class="flex max-w-2xl justify-end gap-2 xl:col-start-2">
				<Button type="button" variant="outline" onclick={oncancel}>{t.monitor.cancel}</Button>
				<Button type="submit" disabled={busy}>{t.monitor.save}</Button>
			</div>
		</div>
	</form>
</main>
