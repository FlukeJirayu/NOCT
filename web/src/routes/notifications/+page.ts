import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:notifications');
	const [channels, settings] = await Promise.all([api.GET('/notifications'), api.GET('/settings')]);
	return { items: channels.data?.items ?? null, settings: settings.data ?? null }; // null = loading failed
};
