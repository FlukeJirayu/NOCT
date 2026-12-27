import { api } from '#lib/api/client.js';
import type { groupPlans } from '#lib/containers.js';
import { emptyForm, toInput } from '#lib/monitor-form.js';
import { deleteMonitor, monitors } from '#lib/monitors.svelte.js';

type Plan = ReturnType<typeof groupPlans>[number];
const MAX = 50; // DockerConfig.containers maxItems

// The last run, for the containers page to show.
export const grouping = $state<{
	busy: boolean;
	result: { made: number; failed: string[]; kept: number } | null;
}>({ busy: false, result: null });

// Creates a docker monitor for each project, named after it, with the default settings and
// alert channels. With replaceSingles, the monitors of its single containers are deleted.
// One request at a time: a failure names its project, and the rest still run.
export async function createGroups(list: Plan[], replaceSingles: boolean) {
	grouping.busy = true;
	const made: Plan[] = [];
	const failed: string[] = [];
	let kept = 0;
	try {
		const channels = (await api.GET('/notifications')).data?.items ?? [];
		const notificationIds = channels.filter((c) => c.isDefault).map((c) => c.id);
		for (const p of list) {
			const body = toInput({
				...emptyForm(),
				type: 'docker',
				name: p.project,
				containers: p.members.slice(0, MAX),
				notificationIds
			});
			const ok = await api.POST('/monitors', { body }).then(
				({ response }) => response.ok,
				() => false
			);
			if (ok) made.push(p);
			else failed.push(p.project);
		}
		if (replaceSingles)
			for (const id of made.flatMap((p) => p.singles)) kept += Number(!(await deleteMonitor(id)));
		await monitors.refetch();
	} finally {
		grouping.busy = false;
	}
	grouping.result = { made: made.length, failed, kept };
}
