import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ url }) => {
	const { data } = await api.GET('/notifications');
	// ?container=web&container=db&name=shop comes from the Container page: start a docker
	// monitor for those containers.
	const containers = url.searchParams.getAll('container');
	return {
		channels: data?.items ?? [],
		containers,
		name: url.searchParams.get('name') ?? containers[0] ?? ''
	};
};
