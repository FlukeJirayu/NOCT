// Groups containers by Compose project, by name; those without one come last.
export function groupByProject<T extends { project: string }>(
	items: T[]
): { project: string; items: T[] }[] {
	return Object.entries(Object.groupBy(items, (c) => c.project))
		.map(([project, items]) => ({ project, items: items ?? [] }))
		.sort((a, b) => Number(!a.project) - Number(!b.project) || a.project.localeCompare(b.project));
}
