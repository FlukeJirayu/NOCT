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
