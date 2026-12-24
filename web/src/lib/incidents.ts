import type { components } from '#lib/api/schema.js';

// since: when it began by this browser's clock, so an ongoing one can count on from the
// duration that the server gave.
export type Incident = components['schemas']['Incident'] & { since: number };

const UNITS = [
	['days', 86_400],
	['hours', 3600],
	['minutes', 60],
	['seconds', 1]
] as const;
type Part = { unit: (typeof UNITS)[number][0]; n: number };

// A duration in its largest unit and the next smaller one, without zeros: 3 min 20 s, 2 h.
export function durationParts(seconds: number): Part[] {
	const s = Math.max(0, Math.floor(seconds));
	const first = UNITS.findIndex(([, size]) => s >= size);
	if (first === -1) return [{ unit: 'seconds', n: 0 }];
	return UNITS.slice(first, first + 2)
		.map(([unit, size], i) => ({
			unit,
			n: Math.floor((i ? s % UNITS[first][1] : s) / size)
		}))
		.filter((p) => p.n > 0);
}

type Row = Pick<Incident, 'id' | 'startedAt'>;

const newestFirst = (a: Row, b: Row) =>
	Date.parse(b.startedAt) - Date.parse(a.startedAt) || b.id - a.id;

// Puts the latest state of some incidents into the list. Those that keep() refuses leave it.
// While older pages are not loaded, an incident older than the list is left for its page.
export function mergeIncidents<T extends Row>(
	list: T[],
	fresh: T[],
	keep: (i: T) => boolean,
	morePages: boolean
): T[] {
	const ids = new Set(fresh.map((i) => i.id));
	const last = list.at(-1);
	const inReach = (i: T) => !morePages || !last || newestFirst(i, last) <= 0;
	return [
		...list.filter((i) => !ids.has(i.id)),
		...fresh.filter((i) => keep(i) && inReach(i))
	].sort(newestFirst);
}

// The next page after the list. An incident that a live update already added stays as it is.
export function appendPage<T extends Row>(list: T[], page: T[]): T[] {
	const ids = new Set(list.map((i) => i.id));
	return [...list, ...page.filter((i) => !ids.has(i.id))];
}
