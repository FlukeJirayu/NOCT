<script lang="ts">
	import { invalidate } from '$app/navigation';
	import LoadFailed from '#lib/components/load-failed.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import StatusPageForm from '#lib/components/status-page-form.svelte';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();
	const L = t.statusPage;
</script>

<main class="page">
	<PageHeader title={L.title} />
	{#if data.page}
		<p class="max-w-3xl text-sm text-muted-foreground">{L.about}</p>
		<StatusPageForm page={data.page} />
	{:else}
		<div class="panel">
			<LoadFailed text={L.loadFailed} onretry={() => invalidate('app:status-page')} />
		</div>
	{/if}
</main>
