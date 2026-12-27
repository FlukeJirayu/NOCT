<script lang="ts">
	import { invalidate } from '$app/navigation';
	import Check from '@lucide/svelte/icons/check';
	import Copy from '@lucide/svelte/icons/copy';
	import Eye from '@lucide/svelte/icons/eye';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash from '@lucide/svelte/icons/trash-2';
	import { api } from '#lib/api/client.js';
	import AutoMonitorSetting from '#lib/components/auto-monitor-setting.svelte';
	import { isHttpsRequired } from '#lib/api/errors.js';
	import { copyText } from '#lib/clipboard.js';
	import type { components } from '#lib/api/schema.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import FormSection from '#lib/components/form-section.svelte';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import TransferCard from '#lib/components/transfer-card.svelte';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { locale, t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	type ApiKey = components['schemas']['ApiKey'];
	let { data }: PageProps = $props();
	const L = t.settings;
	const fmt = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' });
	const day = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' });

	// ---- password ----
	let current = $state('');
	let next = $state('');
	let confirmNext = $state('');
	let pw = $state<{
		current?: string;
		next?: string;
		confirm?: string;
		form?: string;
		ok?: boolean;
	}>({});
	let pwBusy = $state(false);

	async function changePassword(e: SubmitEvent) {
		e.preventDefault();
		if (next !== confirmNext) {
			pw = { confirm: t.errors.passwordMismatch };
			return;
		}
		pwBusy = true;
		try {
			const { error, response } = await api.PUT('/auth/password', {
				body: { currentPassword: current, newPassword: next }
			});
			if (response.ok) {
				pw = { ok: true };
				current = next = confirmNext = '';
			} else if (response.status === 422) {
				const fields = new Set(error?.errors?.map((x) => x.field));
				pw = {
					current: fields.has('currentPassword') ? L.wrongPassword : undefined,
					next: fields.has('newPassword') ? t.errors.passwordLength : undefined
				};
			} else if (response.status === 429) {
				pw = { form: t.errors.tooManyAttempts(Number(response.headers.get('Retry-After')) || 60) };
			} else {
				pw = { form: isHttpsRequired(error) ? t.errors.httpsRequired : t.errors.unknown };
			}
		} catch {
			pw = { form: t.errors.network };
		} finally {
			pwBusy = false;
		}
	}

	// ---- API keys ----
	let keyName = $state('');
	let keyScope = $state<ApiKey['scope']>('write');
	let keyExpiry = $state(''); // yyyy-mm-dd from <input type="date">, '' = never
	let keyError = $state('');
	let keyBusy = $state(false);
	let created = $state<{ name: string; token: string } | null>(null);
	let copied = $state<boolean | 'manual'>(false);
	let tokenField = $state<HTMLInputElement | null>(null);
	let revoking = $state<ApiKey | null>(null);
	let revokeOpen = $state(false);
	let revokeFailed = $state(false);
	const refresh = () => invalidate('app:api-keys');

	async function createKey(e: SubmitEvent) {
		e.preventDefault();
		keyBusy = true;
		keyError = '';
		try {
			// The key works through the whole chosen day, in local time.
			const expiresAt = keyExpiry ? new Date(`${keyExpiry}T23:59:59`).toISOString() : null;
			const {
				data: k,
				error,
				response
			} = await api.POST('/api-keys', {
				body: { name: keyName, scope: keyScope, expiresAt }
			});
			if (k) {
				created = { name: k.name, token: k.token };
				copied = false;
				keyName = keyExpiry = '';
				keyScope = 'write';
				await refresh();
			} else if (response.status === 422) {
				const fields = new Set(error?.errors?.map((x) => x.field));
				keyError = fields.has('expiresAt') ? L.expiryPast : L.nameRequired;
			} else {
				keyError = isHttpsRequired(error) ? t.errors.httpsRequired : t.errors.unknown;
			}
		} catch {
			keyError = t.errors.network;
		} finally {
			keyBusy = false;
		}
	}

	async function copyToken() {
		if (!created) return;
		copied = (await copyText(created.token, tokenField)) || 'manual';
	}

	async function revoke() {
		if (!revoking) return;
		const res = await api
			.DELETE('/api-keys/{apiKeyId}', { params: { path: { apiKeyId: revoking.id } } })
			.catch(() => null);
		revokeFailed = !res?.response.ok && res?.response.status !== 404;
		if (revokeFailed) return;
		revokeOpen = false;
		await refresh();
	}
</script>

<main class="page">
	<PageHeader title={L.title} />

	<AutoMonitorSetting settings={data.settings} onretry={() => invalidate('app:settings')} />

	<FormSection title={L.keysTitle} description={L.keysHint}>
		<div class="grid gap-4">
			{#if created}
				<div class="grid gap-2 rounded-lg border border-primary/40 bg-accent p-3" role="status">
					<p class="text-sm font-medium">{L.createdOnce(created.name)}</p>
					<div class="flex gap-2">
						<Input
							bind:ref={tokenField}
							readonly
							value={created.token}
							aria-label={L.token}
							class="font-mono text-xs"
						/>
						<Button variant="outline" onclick={copyToken}>
							{#if copied === true}<Check />{L.copied}{:else}<Copy />{L.copy}{/if}
						</Button>
					</div>
					{#if copied === 'manual'}<p class="text-xs font-medium">{t.copyManual}</p>{/if}
					<p class="text-xs text-muted-foreground">{L.usage}</p>
				</div>
			{/if}

			<form
				class="grid gap-3 sm:grid-cols-[1fr_1fr_auto] sm:items-end"
				onsubmit={createKey}
				novalidate
			>
				<div class="grid gap-2 sm:col-span-3">
					<Label for="key-name">{L.keyName}</Label>
					<Input
						id="key-name"
						bind:value={keyName}
						maxlength={100}
						placeholder={L.keyNamePlaceholder}
					/>
				</div>
				<div class="grid gap-2">
					<Label for="key-access">{L.access}</Label>
					<NativeSelect.Root
						id="key-access"
						class="w-full"
						bind:value={keyScope}
						aria-describedby="key-access-hint"
					>
						<NativeSelect.Option value="write">{L.scope.write}</NativeSelect.Option>
						<NativeSelect.Option value="read">{L.scope.read}</NativeSelect.Option>
					</NativeSelect.Root>
				</div>
				<div class="grid gap-2">
					<Label for="key-expiry">{L.expiry}</Label>
					<Input id="key-expiry" type="date" bind:value={keyExpiry} />
				</div>
				<Button type="submit" disabled={keyBusy}>{L.create}</Button>
				<p id="key-access-hint" class="text-xs text-muted-foreground sm:col-span-3">
					{L.accessHint}
				</p>
				{#if keyError}<p role="alert" class="text-sm text-destructive sm:col-span-3">
						{keyError}
					</p>{/if}
			</form>

			{#if !data.keys}
				<LoadFailed text={L.loadFailed} onretry={refresh} />
			{:else if data.keys.length === 0}
				<p class="rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground">
					{L.noKeys}
				</p>
			{:else}
				<ul class="divide-y rounded-lg border">
					{#each data.keys as k (k.id)}
						<li class="flex items-center gap-x-4 px-4 py-3">
							<div class="flex min-w-0 grow flex-wrap items-center gap-x-4 gap-y-1">
								<div class="min-w-0 grow">
									<p class="font-medium wrap-anywhere">{k.name}</p>
									<p class="font-mono text-xs text-muted-foreground">{k.prefix}…</p>
								</div>
								<p class="flex items-center gap-1.5 text-sm">
									{#if k.scope === 'read'}<Eye
											class="size-4 text-muted-foreground"
											aria-hidden="true"
										/>{:else}<Pencil class="size-4 text-muted-foreground" aria-hidden="true" />{/if}
									{L.scope[k.scope]}
								</p>
								<div class="text-xs text-muted-foreground">
									<p>
										{k.lastUsedAt ? L.lastUsed(fmt.format(new Date(k.lastUsedAt))) : L.neverUsed}
									</p>
									<p>{k.expiresAt ? L.expires(day.format(new Date(k.expiresAt))) : L.noExpiry}</p>
								</div>
							</div>
							<Button
								variant="ghost"
								size="icon"
								aria-label={L.revokeTitle(k.name)}
								onclick={() => {
									revoking = k;
									revokeFailed = false;
									revokeOpen = true;
								}}
							>
								<Trash class="text-destructive" />
							</Button>
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	</FormSection>

	<TransferCard />

	<FormSection title={L.passwordTitle} description={L.passwordHint}>
		<div>
			<form class="grid max-w-sm gap-4" onsubmit={changePassword} novalidate>
				{#if pw.form}<p role="alert" class="text-sm text-destructive">{pw.form}</p>{/if}
				{#if pw.ok}<p role="status" class="text-sm text-status-up">{L.passwordChanged}</p>{/if}
				<div class="grid gap-2">
					<Label for="pw-current">{L.currentPassword}</Label>
					<Input
						id="pw-current"
						type="password"
						autocomplete="current-password"
						bind:value={current}
						aria-invalid={!!pw.current}
						aria-describedby={pw.current ? 'pw-current-error' : undefined}
					/>
					{#if pw.current}<p id="pw-current-error" class="text-sm text-destructive">
							{pw.current}
						</p>{/if}
				</div>
				<div class="grid gap-2">
					<Label for="pw-next">{L.newPassword}</Label>
					<Input
						id="pw-next"
						type="password"
						autocomplete="new-password"
						bind:value={next}
						aria-invalid={!!pw.next}
						aria-describedby={pw.next ? 'pw-next-error' : undefined}
					/>
					{#if pw.next}<p id="pw-next-error" class="text-sm text-destructive">{pw.next}</p>{/if}
				</div>
				<div class="grid gap-2">
					<Label for="pw-confirm">{L.confirmPassword}</Label>
					<Input
						id="pw-confirm"
						type="password"
						autocomplete="new-password"
						bind:value={confirmNext}
						aria-invalid={!!pw.confirm}
						aria-describedby={pw.confirm ? 'pw-confirm-error' : undefined}
					/>
					{#if pw.confirm}<p id="pw-confirm-error" class="text-sm text-destructive">
							{pw.confirm}
						</p>{/if}
				</div>
				<Button type="submit" disabled={pwBusy} class="justify-self-start">
					{L.changePassword}
				</Button>
			</form>
		</div>
	</FormSection>
</main>

<Dialog.Root bind:open={revokeOpen}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{revoking ? L.revokeTitle(revoking.name) : ''}</Dialog.Title>
			<Dialog.Description>{L.revokeBody}</Dialog.Description>
		</Dialog.Header>
		{#if revokeFailed}<p role="alert" class="text-sm text-destructive">{L.revokeFailed}</p>{/if}
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (revokeOpen = false)}>{t.monitor.cancel}</Button>
			<Button variant="destructive" onclick={revoke}>{L.revoke}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
