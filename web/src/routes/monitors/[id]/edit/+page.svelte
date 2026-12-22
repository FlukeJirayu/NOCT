<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/client.js';
	import MonitorForm from '#lib/components/monitor-form.svelte';
	import { fromMonitor, type MonitorInput } from '#lib/monitor-form.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	async function save(input: MonitorInput) {
		const { error } = await api.PUT('/monitors/{monitorId}', {
			params: { path: { monitorId: data.monitor.id } },
			body: input
		});
		if (error) return error;
		await goto(resolve('/monitors'));
		return null;
	}
</script>

<svelte:head><title>{t.monitor.editTitle} · {t.appName}</title></svelte:head>

<MonitorForm
	title={t.monitor.editTitle}
	initial={fromMonitor(data.monitor)}
	channels={data.channels}
	lockType
	pushUrl={data.monitor.push?.url}
	onsave={save}
	oncancel={() => goto(resolve('/monitors'))}
/>
