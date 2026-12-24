import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:maintenance');
	const { data } = await api.GET('/maintenance');
	return { items: data?.items ?? null }; // null = loading failed
};
