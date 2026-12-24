<script lang="ts">
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { t } from '#lib/strings.js';

	type Notification = components['schemas']['Notification'];
	type NotificationInput = components['schemas']['NotificationInput'];
	type Security = 'none' | 'starttls' | 'tls';
	type NtfyAuth = components['schemas']['NtfyAuth'];
	type Props = { open: boolean; editing: Notification | null; onsaved: () => void };
	let { open = $bindable(), editing, onsaved }: Props = $props();

	const types = ['discord', 'telegram', 'ntfy', 'email', 'webhook'] as const;
	const blank = {
		name: '',
		type: 'discord' as (typeof types)[number],
		isDefault: true,
		webhookUrl: '',
		botToken: '',
		chatId: '',
		smtpHost: '',
		smtpPort: 587,
		security: 'starttls' as Security,
		username: '',
		password: '',
		from: '',
		to: '',
		url: '',
		secret: '',
		serverUrl: '',
		topic: '',
		auth: 'none' as NtfyAuth,
		token: '',
		priority: 4
	};
	let f = $state({ ...blank });
	let errors = $state<Record<string, string>>({});
	let busy = $state(false);
	const L = t.notify;

	// Reset from the row (or blank) each time the dialog opens. Secrets always start blank:
	// on edit "" keeps the stored value.
	$effect(() => {
		if (!open) return;
		// Build a plain object and assign once: reading f here would re-run this effect.
		const n = editing;
		const next = { ...blank };
		if (n) {
			Object.assign(next, { name: n.name, type: n.type, isDefault: n.isDefault });
			if (n.telegram) next.chatId = n.telegram.chatId;
			if (n.webhook) next.url = n.webhook.url;
			if (n.ntfy)
				Object.assign(next, {
					serverUrl: n.ntfy.serverUrl,
					auth: n.ntfy.auth,
					username: n.ntfy.username ?? '',
					priority: n.ntfy.priority
				});
			if (n.email)
				Object.assign(next, {
					smtpHost: n.email.smtpHost,
					smtpPort: n.email.smtpPort,
					security: n.email.security,
					username: n.email.username ?? '',
					from: n.email.from,
					to: n.email.to.join(', ')
				});
		}
		f = next;
		errors = {};
	});

	// A secret is stored only for the ntfy authentication that the channel was saved with.
	const authStored = $derived(editing?.ntfy?.auth === f.auth);
	// What was typed for the previous choice is no longer on screen, so it must not stay.
	function authChanged() {
		f.token = f.password = '';
		f.username = (authStored && editing?.ntfy?.username) || '';
	}

	function body(): NotificationInput {
		const base = { name: f.name.trim(), type: f.type, isDefault: f.isDefault };
		switch (f.type) {
			case 'discord':
				return { ...base, discord: { webhookUrl: f.webhookUrl.trim() } };
			case 'telegram':
				return { ...base, telegram: { botToken: f.botToken.trim(), chatId: f.chatId.trim() } };
			case 'webhook':
				return { ...base, webhook: { url: f.url.trim(), secret: f.secret } };
			case 'ntfy':
				return {
					...base,
					ntfy: {
						serverUrl: f.serverUrl.trim(),
						topic: f.topic.trim(),
						auth: f.auth,
						priority: f.priority,
						// Only the fields on screen: the server refuses a token and a password together.
						...(f.auth === 'token' && { token: f.token.trim() }),
						...(f.auth === 'basic' && { username: f.username.trim(), password: f.password })
					}
				};
			case 'email':
				return {
					...base,
					email: {
						smtpHost: f.smtpHost.trim(),
						smtpPort: f.smtpPort,
						security: f.security,
						username: f.username.trim(),
						password: f.password,
						from: f.from.trim(),
						to: f.to
							.split(',')
							.map((s) => s.trim())
							.filter(Boolean)
					}
				};
		}
	}

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			const { error } = editing
				? await api.PUT('/notifications/{notificationId}', {
						params: { path: { notificationId: editing.id } },
						body: body()
					})
				: await api.POST('/notifications', { body: body() });
			if (error) {
				errors = {};
				// "telegram.botToken" -> botToken, "email.to.0" -> to
				for (const x of error.errors ?? []) {
					const [head, field] = x.field.split('.');
					errors[(types as readonly string[]).includes(head) ? (field ?? 'form') : head] ??=
						x.message;
				}
				if (!error.errors?.length) errors.form = error.detail ?? error.title;
				return;
			}
			open = false;
			onsaved();
		} catch {
			errors = { form: t.errors.network };
		} finally {
			busy = false;
		}
	}
</script>

{#snippet field(
	key:
		| 'name'
		| 'webhookUrl'
		| 'botToken'
		| 'chatId'
		| 'smtpHost'
		| 'username'
		| 'password'
		| 'from'
		| 'to'
		| 'url'
		| 'secret'
		| 'serverUrl'
		| 'topic'
		| 'token',
	label: string,
	opts: {
		secret?: boolean;
		stored?: boolean;
		hint?: string;
		placeholder?: string;
		type?: string;
	} = {}
)}
	<div class="grid content-start gap-2">
		<Label for="n-{key}">{label}</Label>
		<!-- secrets use a password field and never come back from the server -->
		<Input
			id="n-{key}"
			type={opts.secret ? 'password' : (opts.type ?? 'text')}
			autocomplete="off"
			bind:value={f[key]}
			placeholder={opts.secret && editing && opts.stored !== false
				? L.secretKeep
				: opts.placeholder}
			aria-invalid={!!errors[key]}
			aria-describedby={opts.hint ? `n-${key}-hint` : undefined}
		/>
		{#if opts.hint}<p id="n-{key}-hint" class="text-xs text-muted-foreground">{opts.hint}</p>{/if}
		{#if errors[key]}<p class="text-sm text-destructive">{t.monitor.invalid}: {errors[key]}</p>{/if}
	</div>
{/snippet}

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto">
		<form onsubmit={submit} novalidate class="grid gap-4">
			<Dialog.Header>
				<Dialog.Title>{editing ? L.editTitle : L.newTitle}</Dialog.Title>
			</Dialog.Header>
			{#if errors.form}<p role="alert" class="text-sm text-destructive">{errors.form}</p>{/if}
			<div class="grid gap-2">
				<Label for="n-type">{L.type}</Label>
				<NativeSelect.Root
					id="n-type"
					bind:value={f.type}
					disabled={!!editing}
					aria-describedby={editing ? 'n-type-hint' : undefined}
				>
					{#each types as ty (ty)}<NativeSelect.Option value={ty}>
							{L.types[ty]}
						</NativeSelect.Option>{/each}
				</NativeSelect.Root>
				{#if editing}<p id="n-type-hint" class="text-xs text-muted-foreground">
						{L.typeLocked}
					</p>{/if}
			</div>
			{@render field('name', L.name, { placeholder: L.namePlaceholder(L.types[f.type]) })}

			{#if f.type === 'discord'}
				{@render field('webhookUrl', L.webhookUrl, {
					secret: true,
					hint: editing ? L.webhookKeep : L.webhookHint,
					placeholder: 'https://discord.com/api/webhooks/…'
				})}
			{:else if f.type === 'telegram'}
				{@render field('botToken', L.botToken, {
					secret: true,
					hint: L.botTokenHint,
					placeholder: '123456:ABC…'
				})}
				{@render field('chatId', L.chatId, { hint: L.chatIdHint, placeholder: '-1001234567890' })}
			{:else if f.type === 'webhook'}
				{@render field('url', L.url, { hint: L.urlHint, placeholder: 'https://…', type: 'url' })}
				{@render field('secret', L.secret, { secret: true, hint: L.secretHint })}
			{:else if f.type === 'ntfy'}
				{@render field('serverUrl', L.serverUrl, {
					hint: L.serverUrlHint,
					placeholder: 'https://ntfy.example.com',
					type: 'url'
				})}
				{@render field('topic', L.topic, { secret: true, hint: L.topicHint })}
				<div class="grid gap-2">
					<Label for="n-auth">{L.auth}</Label>
					<NativeSelect.Root id="n-auth" bind:value={f.auth} onchange={authChanged}>
						{#each ['none', 'token', 'basic'] as const as a (a)}<NativeSelect.Option value={a}>
								{L.authOptions[a]}
							</NativeSelect.Option>{/each}
					</NativeSelect.Root>
				</div>
				{#if f.auth === 'token'}
					{@render field('token', L.token, { secret: true, stored: authStored })}
				{:else if f.auth === 'basic'}
					<div class="grid gap-4 sm:grid-cols-2">
						{@render field('username', L.ntfyUsername)}
						{@render field('password', L.ntfyPassword, { secret: true, stored: authStored })}
					</div>
				{/if}
				<div class="grid gap-2">
					<Label for="n-priority">{L.priority}</Label>
					<NativeSelect.Root
						id="n-priority"
						bind:value={f.priority}
						aria-describedby="n-priority-hint"
					>
						{#each [5, 4, 3, 2, 1] as const as p (p)}<NativeSelect.Option value={p}>
								{L.priorityOptions[p]}
							</NativeSelect.Option>{/each}
					</NativeSelect.Root>
					<p id="n-priority-hint" class="text-xs text-muted-foreground">{L.priorityHint}</p>
				</div>
			{:else}
				<div class="grid gap-4 sm:grid-cols-[1fr_6rem]">
					{@render field('smtpHost', L.smtpHost, { placeholder: 'smtp.gmail.com' })}
					<div class="grid content-start gap-2">
						<Label for="n-smtpPort">{L.smtpPort}</Label>
						<Input
							id="n-smtpPort"
							type="number"
							bind:value={f.smtpPort}
							aria-invalid={!!errors.smtpPort}
						/>
					</div>
				</div>
				<div class="grid gap-2">
					<Label for="n-security">{L.security}</Label>
					<NativeSelect.Root id="n-security" bind:value={f.security}>
						{#each ['starttls', 'tls', 'none'] as const as s (s)}<NativeSelect.Option value={s}>
								{L.securityOptions[s]}
							</NativeSelect.Option>{/each}
					</NativeSelect.Root>
				</div>
				<div class="grid gap-4 sm:grid-cols-2">
					{@render field('username', L.username)}
					{@render field('password', L.password, { secret: true })}
				</div>
				{@render field('from', L.from, { placeholder: 'monitor@example.com', type: 'email' })}
				{@render field('to', L.to, { hint: L.toHint, placeholder: 'ops@example.com' })}
			{/if}

			<div class="flex items-center gap-2">
				<Checkbox id="n-default" bind:checked={f.isDefault} />
				<Label for="n-default" class="font-normal">{L.isDefault}</Label>
			</div>
			<Dialog.Footer>
				<Button type="button" variant="outline" onclick={() => (open = false)}>
					{t.monitor.cancel}
				</Button>
				<Button type="submit" disabled={busy}>{t.monitor.save}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
