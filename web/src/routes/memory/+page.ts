import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:memory');
	const { data } = await api.GET('/memory').catch(() => ({ data: undefined }));
	return { memory: data ?? null };
};
