<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api } from '#lib/api/client.js';
	import LogViewer from '#lib/components/log-viewer.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { groupByProject } from '#lib/containers.js';
	import { t } from '#lib/strings.js';

	const L = t.containers;
	const name = $derived(page.params.name ?? '');

	// The other containers, to switch logs without going back to the list. The page works
	// without them: the picker shows only once the list has loaded.
	let others = $state<{ name: string; project: string }[]>([]);
	$effect(() => {
		void api
			.GET('/containers')
			.then(({ data }) => data && (others = data.items))
			.catch(() => {});
	});
	// The open container stays in the list even after Docker has removed it.
	const groups = $derived(
		groupByProject(
			others.some((c) => c.name === name) ? others : [...others, { name, project: '' }]
		)
	);
	function open(e: Event) {
		void goto(
			resolve('/containers/[name]', { name: (e.currentTarget as HTMLSelectElement).value })
		);
	}
</script>

<!-- 3.5rem is the top bar, which only small screens have. -->
<main class="flex h-[calc(100dvh-3.5rem)] flex-col px-4 sm:px-6 lg:h-dvh">
	<PageHeader title={name} back={{ href: resolve('/containers'), label: L.back }}>
		{#if others.length > 1}
			<NativeSelect.Root
				value={name}
				aria-label={L.switchTo}
				class="max-w-full sm:max-w-64"
				onchange={open}
			>
				{#each groups as g (g.project)}
					<NativeSelect.OptGroup label={g.project || L.noProject}>
						{#each g.items as c (c.name)}
							<NativeSelect.Option value={c.name}>{c.name}</NativeSelect.Option>
						{/each}
					</NativeSelect.OptGroup>
				{/each}
			</NativeSelect.Root>
		{/if}
	</PageHeader>
	<div class="min-h-0 flex-1 py-4"><LogViewer names={[name]} /></div>
</main>
