import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:notifications');
	const { data } = await api.GET('/notifications');
	return { items: data?.items ?? null }; // null = loading failed
};
