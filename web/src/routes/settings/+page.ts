import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:api-keys');
	const { data } = await api.GET('/api-keys');
	return { keys: data?.items ?? null }; // null = loading failed
};
