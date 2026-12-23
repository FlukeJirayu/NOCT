import { error } from '@sveltejs/kit';
import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ params }) => {
	const [{ data, response }, channels] = await Promise.all([
		api.GET('/monitors/{monitorId}', { params: { path: { monitorId: Number(params.id) } } }),
		api.GET('/notifications')
	]);
	if (!data) error(response.status, 'monitor not loaded');
	return { monitor: data, channels: channels.data?.items ?? [] };
};
