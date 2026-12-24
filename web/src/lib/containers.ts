// Groups containers by Compose project, by name; those without one come last.
export function groupByProject<T extends { project: string }>(
	items: T[]
): { project: string; items: T[] }[] {
	return Object.entries(Object.groupBy(items, (c) => c.project))
		.map(([project, items]) => ({ project, items: items ?? [] }))
		.sort((a, b) => Number(!a.project) - Number(!b.project) || a.project.localeCompare(b.project));
}

// How a container is shown. A stopped container is 'paused' (grey), not red: Docker's
// state cannot tell a planned stop from a crash, and red is kept for what a monitor
// reports as down.
export function containerKind(c: {
	state: string;
	health?: string | null;
}): 'up' | 'pending' | 'paused' {
	if (c.state === 'running' && c.health !== 'unhealthy' && c.health !== 'starting') return 'up';
	if (c.state === 'running' || c.state === 'restarting') return 'pending';
	return 'paused';
}
