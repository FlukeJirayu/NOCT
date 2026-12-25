import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:status-page');
	const { data } = await api.GET('/status-page');
	return { page: data ?? null }; // null = loading failed
};
