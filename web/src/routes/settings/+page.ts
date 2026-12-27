import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:api-keys');
	depends('app:settings');
	const [keys, settings] = await Promise.all([api.GET('/api-keys'), api.GET('/settings')]);
	return { keys: keys.data?.items ?? null, settings: settings.data ?? null }; // null = loading failed
};
