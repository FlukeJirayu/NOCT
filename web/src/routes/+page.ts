import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:memory');
	const [memory, channels] = await Promise.all([
		api.GET('/memory').catch(() => null),
		api.GET('/notifications').catch(() => null)
	]);
	// null = loading failed, which is not the same as none.
	return { memory: memory?.data ?? null, channels: channels?.data?.items ?? null };
};
