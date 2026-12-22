import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ url }) => {
	const { data } = await api.GET('/notifications');
	// ?container=web&container=db&name=shop comes from the Container page: start a docker
	// monitor for those containers. ?type=memory from the memory page: start a RAM alert, for
	// the host if no container is given.
	const containers = url.searchParams.getAll('container');
	return {
		channels: data?.items ?? [],
		containers,
		memory: url.searchParams.get('type') === 'memory',
		name: url.searchParams.get('name') ?? containers[0] ?? ''
	};
};
