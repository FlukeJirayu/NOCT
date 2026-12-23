<script lang="ts">
	import { goto, invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/client.js';
	import { credentialErrors } from '#lib/api/errors.js';
	import CredentialsForm from '#lib/components/credentials-form.svelte';
	import { t } from '#lib/strings.js';

	async function login(username: string, password: string) {
		const { error, response } = await api.POST('/auth/login', { body: { username, password } });
		if (!response.ok) return credentialErrors(response, error);
		await invalidateAll();
		await goto(resolve('/'));
		return null;
	}
</script>

<CredentialsForm
	title={t.login.title}
	description={t.login.description}
	submitLabel={t.login.submit}
	autocomplete="current-password"
	onsubmit={login}
/>
