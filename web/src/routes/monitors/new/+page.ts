import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ url }) => {
	const { data } = await api.GET('/notifications');
	// ?container=web comes from the Container page: start a docker monitor for it.
	return { channels: data?.items ?? [], container: url.searchParams.get('container') ?? '' };
};
