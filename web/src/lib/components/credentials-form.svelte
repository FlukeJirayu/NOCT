<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import type { FormErrors } from '#lib/api/errors.js';
	import { t } from '#lib/strings.js';

	type Props = {
		title: string;
		description: string;
		submitLabel: string;
		confirm?: boolean;
		autocomplete: 'current-password' | 'new-password';
		onsubmit: (username: string, password: string) => Promise<FormErrors | null>;
	};
	let {
		title,
		description,
		submitLabel,
		confirm = false,
		autocomplete,
		onsubmit
	}: Props = $props();

	let username = $state('');
	let password = $state('');
	let confirmValue = $state('');
	let errors = $state<FormErrors>({});
	let busy = $state(false);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (confirm && password !== confirmValue) {
			errors = { confirm: t.errors.passwordMismatch };
			return;
		}
		busy = true;
		try {
			errors = (await onsubmit(username, password)) ?? {};
		} catch {
			errors = { form: t.errors.network };
		} finally {
			busy = false;
		}
	}
</script>

<main class="flex min-h-svh flex-col items-center justify-center gap-6 p-4">
	<!-- brand guide: the stacked logo goes in the middle of the sign-in page -->
	<img src="/brand/noct-full.svg" alt="Noct" width="140" height="119" class="dark:hidden" />
	<img
		src="/brand/noct-full-dark.svg"
		alt="Noct"
		width="140"
		height="119"
		class="hidden dark:block"
	/>
	<Card.Root class="w-full max-w-sm">
		<Card.Header>
			<Card.Title><h1 class="text-xl">{title}</h1></Card.Title>
			<Card.Description>{description}</Card.Description>
		</Card.Header>
		<Card.Content>
			<form class="grid gap-4" onsubmit={submit} novalidate>
				{#if errors.form}
					<p role="alert" class="text-sm text-destructive">{errors.form}</p>
				{/if}
				<div class="grid gap-2">
					<Label for="username">{t.username}</Label>
					<Input
						id="username"
						bind:value={username}
						autocomplete="username"
						required
						aria-invalid={!!errors.username}
						aria-describedby={errors.username ? 'username-error' : undefined}
					/>
					{#if errors.username}<p id="username-error" class="text-sm text-destructive">
							{errors.username}
						</p>{/if}
				</div>
				<div class="grid gap-2">
					<Label for="password">{t.password}</Label>
					<Input
						id="password"
						type="password"
						bind:value={password}
						{autocomplete}
						required
						aria-invalid={!!errors.password}
						aria-describedby={errors.password ? 'password-error' : undefined}
					/>
					{#if errors.password}<p id="password-error" class="text-sm text-destructive">
							{errors.password}
						</p>{/if}
				</div>
				{#if confirm}
					<div class="grid gap-2">
						<Label for="confirm">{t.confirmPassword}</Label>
						<Input
							id="confirm"
							type="password"
							bind:value={confirmValue}
							autocomplete="new-password"
							required
							aria-invalid={!!errors.confirm}
							aria-describedby={errors.confirm ? 'confirm-error' : undefined}
						/>
						{#if errors.confirm}<p id="confirm-error" class="text-sm text-destructive">
								{errors.confirm}
							</p>{/if}
					</div>
				{/if}
				<Button type="submit" disabled={busy}>{submitLabel}</Button>
			</form>
		</Card.Content>
	</Card.Root>
</main>
