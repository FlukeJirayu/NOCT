<script lang="ts">
	import { goto, invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/client.js';
	import { credentialErrors } from '#lib/api/errors.js';
	import CredentialsForm from '#lib/components/credentials-form.svelte';
	import { t } from '#lib/strings.js';

	async function setup(username: string, password: string, setupToken: string) {
		const { error, response } = await api.POST('/auth/setup', {
			body: { username, password, setupToken }
		});
		if (!response.ok) return credentialErrors(response, error);
		await invalidateAll();
		await goto(resolve('/'));
		return null;
	}
</script>

<svelte:head><title>{t.setup.title} · {t.appName}</title></svelte:head>

<CredentialsForm
	title={t.setup.title}
	description={t.setup.description}
	submitLabel={t.setup.submit}
	confirm
	token
	autocomplete="new-password"
	onsubmit={setup}
/>
