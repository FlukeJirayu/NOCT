<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import LogViewer from '#lib/components/log-viewer.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { t } from '#lib/strings.js';

	const L = t.containers;
	const name = $derived(page.params.name ?? '');
</script>

<svelte:head><title>{name} · {L.title} · {t.appName}</title></svelte:head>

<!-- 3.5rem is the top bar, which only small screens have. -->
<main class="flex h-[calc(100dvh-3.5rem)] flex-col lg:h-dvh">
	<PageHeader title={name} back={{ href: resolve('/containers'), label: L.back }} />
	<div class="min-h-0 flex-1 p-4 sm:px-6"><LogViewer names={[name]} /></div>
</main>
