<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/client.js';
	import MonitorForm from '#lib/components/monitor-form.svelte';
	import { emptyForm, type MonitorInput } from '#lib/monitor-form.js';
	import { t } from '#lib/strings.js';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	async function save(input: MonitorInput, replaceIds: number[]) {
		const { data, error } = await api.POST('/monitors', { body: input });
		if (error) return error;
		// The new monitor exists; one that fails to delete simply stays on the dashboard.
		await Promise.allSettled(
			replaceIds.map((monitorId) =>
				api.DELETE('/monitors/{monitorId}', { params: { path: { monitorId } } })
			)
		);
		// Push: open the edit page, where the URL to give the cron job is shown.
		await goto(
			data.type === 'push'
				? resolve('/monitors/[id]/edit', { id: String(data.id) })
				: resolve('/monitors')
		);
		return null;
	}
</script>

<svelte:head><title>{t.monitor.newTitle} · {t.appName}</title></svelte:head>

<MonitorForm
	title={t.monitor.newTitle}
	initial={{
		...emptyForm(),
		...(data.memory
			? {
					type: 'memory' as const,
					name: t.memory.alertName(data.containers),
					memoryOf: data.containers.length ? ('containers' as const) : ('host' as const),
					containers: data.containers
				}
			: data.containers.length
				? { type: 'docker' as const, name: data.name, containers: data.containers }
				: {}),
		notificationIds: data.channels.filter((c) => c.isDefault).map((c) => c.id)
	}}
	channels={data.channels}
	onsave={save}
	oncancel={() => goto(resolve('/monitors'))}
/>
