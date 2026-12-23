import { error } from '@sveltejs/kit';
import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params, depends }) => {
	depends('app:monitor');
	const monitorId = Number(params.id);
	const path = { params: { path: { monitorId } } };
	const [m, stats, changes] = await Promise.all([
		api.GET('/monitors/{monitorId}', path),
		api.GET('/monitors/{monitorId}/stats', path),
		api.GET('/monitors/{monitorId}/changes', {
			params: { path: { monitorId }, query: { limit: 20 } }
		})
	]);
	if (!m.data) error(m.response.status, 'monitor not loaded');
	return {
		monitor: m.data,
		stats: stats.data ?? null,
		changes: changes.data ?? { items: [], nextBefore: null }
	};
};
