import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:memory');
	// Two days of server RAM: one to draw, one before it to compare with.
	const from = new Date(Date.now() - 48 * 3_600_000).toISOString();
	// Not awaited: a slow Docker must not hold up the page. Fails when Docker is not connected;
	// 503 means DOCKER_HOST is not set.
	const containers = api
		.GET('/containers')
		.then((r) => ({ items: r.data?.items ?? null, off: r.response.status === 503 }))
		.catch(() => ({ items: null, off: false }));
	const [memory, channels, history] = await Promise.all([
		api.GET('/memory').catch(() => null),
		api.GET('/notifications').catch(() => null),
		api.GET('/memory/history', { params: { query: { from, resolution: '10m' } } }).catch(() => null)
	]);
	// null = loading failed, which is not the same as none.
	return {
		memory: memory?.data ?? null,
		channels: channels?.data?.items ?? null,
		containers,
		ramHistory: history?.data?.series[0]?.points ?? []
	};
};
