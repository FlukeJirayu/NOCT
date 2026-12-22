import { api } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';

export type ContainerMemory = components['schemas']['ContainerMemory'];

// Units of 1024, as `docker stats` and `free -h` count them.
export function formatBytes(n: number): string {
	const units = ['B', 'KB', 'MB', 'GB', 'TB'];
	let i = 0;
	while (n >= 1024 && i < units.length - 1) {
		n /= 1024;
		i++;
	}
	return `${n < 10 && i > 2 ? n.toFixed(2) : n < 100 && i > 0 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
}

const NEAR_LIMIT = 0.8;

export function nearLimit(c: ContainerMemory): boolean {
	return c.limitBytes !== null && c.usedBytes >= c.limitBytes * NEAR_LIMIT;
}

export type MemoryRange = '1h' | '24h' | '7d' | '30d';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const ranges: Record<MemoryRange, { ms: number; res: 'raw' | '10m' | '1h'; step: number }> = {
	'1h': { ms: HOUR, res: 'raw', step: MINUTE },
	'24h': { ms: 24 * HOUR, res: '10m', step: 10 * MINUTE },
	'7d': { ms: 7 * 24 * HOUR, res: '10m', step: 10 * MINUTE },
	'30d': { ms: 30 * 24 * HOUR, res: '1h', step: HOUR }
};

// History of the named containers, or of the host without names. null = loading failed.
export async function memoryHistory(range: MemoryRange, names: string[] = []) {
	const { ms, res, step } = ranges[range];
	const to = Date.now();
	const from = to - ms;
	const { data } = await api
		.GET('/memory/history', {
			params: {
				query: {
					from: new Date(from).toISOString(),
					resolution: res,
					...(names.length ? { name: names } : {})
				}
			}
		})
		.catch(() => ({ data: undefined }));
	return data ? { series: data.series, from, to, step } : null;
}
