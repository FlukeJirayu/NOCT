import { api } from '#lib/api/client.js';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ depends }) => {
	depends('app:memory');
	// Two days of server RAM: one to draw, one before it to compare with.
	const from = new Date(Date.now() - 48 * 3_600_000).toISOString();
	const [memory, channels, containers, history] = await Promise.all([
		api.GET('/memory').catch(() => null),
		api.GET('/notifications').catch(() => null),
		api.GET('/containers').catch(() => null), // fails when Docker is not connected
		api.GET('/memory/history', { params: { query: { from, resolution: '10m' } } }).catch(() => null)
	]);
	// null = loading failed, which is not the same as none.
	return {
		memory: memory?.data ?? null,
		channels: channels?.data?.items ?? null,
		containers: containers?.data?.items ?? null,
		ramHistory: history?.data?.series[0]?.points ?? []
	};
};
