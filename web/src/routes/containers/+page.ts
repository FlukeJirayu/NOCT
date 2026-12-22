import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:containers');
	const { data, error, response } = await api.GET('/containers');
	return {
		containers: data?.items ?? [],
		// 503: DOCKER_HOST unset. Other errors carry the Docker API's message.
		off: response.status === 503,
		error: response.status === 503 ? null : (error?.detail ?? error?.title ?? null)
	};
};
