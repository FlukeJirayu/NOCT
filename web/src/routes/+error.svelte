<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { Button } from '#lib/components/ui/button/index.js';
	import { t } from '#lib/strings.js';

	// 400: an id that is not a number
	const missing = $derived(page.status === 404 || page.status === 400);
	const title = $derived(
		!missing
			? t.errors.pageFailed
			: page.route.id?.startsWith('/monitors/[id]')
				? t.monitor.notFound
				: t.errors.pageNotFound
	);
	let busy = $state(false);

	async function retry() {
		busy = true;
		await invalidateAll().finally(() => (busy = false));
	}
</script>

<svelte:head><title>{title} · {t.appName}</title></svelte:head>

<main class="grid justify-items-center gap-3 px-4 py-20 text-center">
	<TriangleAlert class="size-8 text-status-pending" aria-hidden="true" />
	<h1 class="text-lg font-semibold">{title}</h1>
	<p class="max-w-md text-muted-foreground">
		{missing ? t.errors.notFoundBody : t.errors.pageFailedBody}
	</p>
	{#if missing}
		<Button href={resolve('/')}>{t.errors.toOverview}</Button>
	{:else}
		<Button disabled={busy} onclick={retry}>{busy ? t.home.loading : t.containers.retry}</Button>
	{/if}
</main>
