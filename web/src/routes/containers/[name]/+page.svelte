<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import LogViewer from '#lib/components/log-viewer.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { t } from '#lib/strings.js';

	const L = t.containers;
	const name = $derived(page.params.name ?? '');
</script>

<svelte:head><title>{name} · {L.title} · {t.appName}</title></svelte:head>

<main class="mx-auto flex h-[calc(100dvh-3.5rem)] max-w-6xl flex-col gap-3 p-4 sm:p-6">
	<div class="flex flex-wrap items-center gap-x-3 gap-y-1">
		<Button variant="ghost" size="sm" href={resolve('/containers')} class="-ml-2">
			<ArrowLeft aria-hidden="true" />{L.back}
		</Button>
		<h1 class="font-mono text-xl font-bold break-all">{name}</h1>
	</div>
	<div class="min-h-0 flex-1"><LogViewer names={[name]} /></div>
</main>
