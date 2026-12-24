import type { components } from '#lib/api/schema.js';

type Summary = components['schemas']['MonitorSummary'];

// The monitors page's filters. notAlerting keeps the monitors whose alerts reach nobody:
// no channel, or every channel fails.
export function filterMonitors<
	T extends Pick<Summary, 'name' | 'target' | 'status' | 'tags' | 'alerts'>
>(
	items: T[],
	f: { q: string; status: Summary['status'] | null; tag: string | null; notAlerting: boolean }
): T[] {
	const q = f.q.trim().toLowerCase();
	return items.filter(
		(m) =>
			(!f.status || m.status === f.status) &&
			(!f.tag || m.tags.includes(f.tag)) &&
			(!f.notAlerting || m.alerts !== 'ok') &&
			(!q || m.name.toLowerCase().includes(q) || m.target.toLowerCase().includes(q))
	);
}
