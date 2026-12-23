import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:containers');
	const [{ data, error, response }, memory] = await Promise.all([
		api.GET('/containers'),
		api.GET('/memory').catch(() => null) // the list works without it
	]);
	return {
		containers: data?.items ?? [],
		memory: Object.fromEntries((memory?.data?.containers ?? []).map((c) => [c.name, c.usedBytes])),
		// 503: DOCKER_HOST unset. Other errors carry the Docker API's message.
		off: response.status === 503,
		error: data || response.status === 503 ? null : (error?.detail ?? error?.title ?? '')
	};
};
