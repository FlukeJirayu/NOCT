import { untrack } from 'svelte';
import type { components } from '#lib/api/schema.js';
import { matchRank, searchWords } from './search.ts';

type Summary = components['schemas']['MonitorSummary'];

// The status to show. While Docker does not answer, the server keeps the last status of a
// monitor, but its latest check says that nobody knows how it is now. In a maintenance window
// that is planned, and the server says so.
export function shownStatus(m: Pick<Summary, 'status' | 'recent'>): Summary['status'] {
	return !['paused', 'maintenance'].includes(m.status) && m.recent.at(-1)?.status === 'unknown'
		? 'unknown'
		: m.status;
}

// Whether a monitor needs a look: down, not confirmed yet, or unknown.
export function isProblem(m: Pick<Summary, 'status' | 'recent'>): boolean {
	return statuses.indexOf(shownStatus(m)) < statuses.indexOf('maintenance');
}

// No channel, or every channel fails. A paused monitor sends no alerts by choice.
export function alertsNobody(m: Pick<Summary, 'status' | 'alerts'>): boolean {
	return m.alerts !== 'ok' && m.status !== 'paused';
}

// Whether a monitor belongs under a status in the filter. One that passes its checks during a
// maintenance window is under both "up" and "maintenance".
export function hasStatus(
	m: Pick<Summary, 'status' | 'recent' | 'maintenance'>,
	status: Summary['status'] | null
): boolean {
	return shownStatus(m) === status || (status === 'maintenance' && !!m.maintenance?.active);
}

// What a search looks in besides the name. A memory monitor is shown as RAM.
export function searchFields(m: Pick<Summary, 'target' | 'type' | 'tags'>): string[] {
	return [m.target, ...m.tags, m.type, ...(m.type === 'memory' ? ['ram'] : [])];
}

// The monitors page's filters. notAlerting keeps the monitors whose alerts reach nobody.
// The shown status is untracked here and in sortMonitors: it reads the latest check, which is
// new on every beat. The page tracks it as one string instead.
export function filterMonitors<
	T extends Pick<
		Summary,
		'name' | 'target' | 'type' | 'status' | 'recent' | 'tags' | 'alerts' | 'pinned' | 'maintenance'
	>
>(
	items: T[],
	f: {
		q: string;
		status: Summary['status'] | null;
		type: Summary['type'] | null;
		tag: string | null;
		notAlerting: boolean;
		pinned: boolean;
	}
): T[] {
	const words = searchWords(f.q);
	return items.filter(
		(m) =>
			(!f.status || untrack(() => hasStatus(m, f.status))) &&
			(!f.type || m.type === f.type) &&
			(!f.tag || m.tags.includes(f.tag)) &&
			(!f.notAlerting || alertsNobody(m)) &&
			(!f.pinned || m.pinned) &&
			matchRank(words, m.name, searchFields(m)) !== null
	);
}

// Problems first, then a check that fails during maintenance: below the problems, above what is
// healthy. Also the order of the status filter.
export const statuses: Summary['status'][] = [
	'down',
	'pending',
	'unknown',
	'maintenance',
	'up',
	'paused'
];
// A record, so that a new type cannot be left out.
const types = Object.keys({
	http: 0,
	tcp: 0,
	ping: 0,
	dns: 0,
	push: 0,
	docker: 0,
	memory: 0,
	metric: 0,
	disk: 0
} satisfies Record<Summary['type'], 0>) as Summary['type'][];
const sortKeys = ['name', 'status', 'response', 'uptime'] as const;
export type SortKey = (typeof sortKeys)[number];
type Order = { key: SortKey; dir: 'asc' | 'desc' };
// null: the default order, which is status ascending: down, pending, unknown,
// maintenance, pinned, then the rest
export type Sort = Order | null;
const byStatus: Order = { key: 'status', dir: 'asc' };

// What a click on a column header does: ascending, descending, then the default order.
export function nextSort(sort: Sort, key: SortKey): Sort {
	const now = sort ?? byStatus;
	if (now.key === key) return now.dir === 'asc' ? { key, dir: 'desc' } : null;
	return key === byStatus.key ? null : { key, dir: 'asc' };
}

// Paused monitors are last, and before them those with no value in the sorted column, in both
// directions. Equal ones are by name, A to Z in both directions.
// Only the default order looks at pins, and after the problems: a pin never hides an outage.
// Response and uptime are untracked: a new number alone does not reorder the list, or it would
// move on almost every check.
export function sortMonitors<
	T extends Pick<Summary, 'name' | 'status' | 'recent' | 'lastResponseMs' | 'uptime24h' | 'pinned'>
>(items: T[], sort: Sort, locale: string): T[] {
	const { key, dir } = sort ?? byStatus;
	const usePins = key === byStatus.key && dir === byStatus.dir;
	const sign = dir === 'asc' ? 1 : -1;
	const names = new Intl.Collator(locale, { numeric: true }); // faster than localeCompare
	return items
		.map((m) => {
			const value = {
				name: 0,
				status: statuses.indexOf(untrack(() => shownStatus(m))),
				response: untrack(() => m.lastResponseMs),
				uptime: untrack(() => m.uptime24h)
			}[key];
			const last = m.status === 'paused' ? 2 : value === null ? 1 : 0;
			const failing = untrack(() => statuses.indexOf(shownStatus(m))) < statuses.indexOf('up');
			const group = !usePins || failing ? 0 : m.pinned ? 1 : 2;
			return { m, name: m.name, value, last, group };
		})
		.sort(
			(a, b) =>
				a.group - b.group ||
				a.last - b.last ||
				sign * ((a.value ?? 0) - (b.value ?? 0)) ||
				(key === 'name' ? sign : 1) * names.compare(a.name, b.name)
		)
		.map((x) => x.m);
}

const PINNED_MAX = 8;

// The pinned monitors in the menu and on the overview. A problem is never among those left out,
// but the ones shown are by name, so that a link stays in its place when a status changes.
export function pinnedShown<T extends Parameters<typeof sortMonitors>[0][number]>(
	items: T[],
	locale: string
): { shown: T[]; total: number } {
	const all = items.filter((m) => m.pinned);
	all.forEach(shownStatus); // tracked, unlike in sortMonitors
	const kept = sortMonitors(all, null, locale).slice(0, PINNED_MAX);
	return { shown: sortMonitors(kept, { key: 'name', dir: 'asc' }, locale), total: all.length };
}

// The items in the order of ids, without those that are gone.
export function inOrder<T extends Pick<Summary, 'id'>>(items: T[], ids: number[]): T[] {
	const byId = new Map(items.map((m) => [m.id, m]));
	return ids.flatMap((id) => byId.get(id) ?? []);
}

type Filters = Parameters<typeof filterMonitors>[1];
export type View = Filters & { sort: Sort };
export const noFilters: Filters = {
	q: '',
	status: null,
	type: null,
	tag: null,
	notAlerting: false,
	pinned: false
};

// The filters and the order are in the page's URL. An unknown value counts as not set.
export function viewFromUrl(params: Pick<URLSearchParams, 'get'>): View {
	const key = sortKeys.find((k) => k === params.get('sort'));
	const dir = params.get('dir') === 'desc' ? 'desc' : 'asc';
	return {
		q: params.get('q') ?? '',
		status: statuses.find((s) => s === params.get('status')) ?? null,
		type: types.find((x) => x === params.get('type')) ?? null,
		tag: params.get('tag') || null,
		notAlerting: params.get('alerts') === 'nobody',
		pinned: params.get('pinned') === '1',
		sort: key && (key !== byStatus.key || dir !== byStatus.dir) ? { key, dir } : null
	};
}

// The query string for a view, with '?' unless empty. Other parameters stay.
export function viewToUrl(search: string, view: View): '' | `?${string}` {
	const { q, status, type, tag, notAlerting, pinned, sort } = view;
	const params = new URLSearchParams(search);
	for (const [k, v] of Object.entries({
		q: q.trim(),
		status,
		type,
		tag,
		alerts: notAlerting && 'nobody',
		pinned: pinned && '1',
		sort: sort?.key,
		dir: sort?.dir
	})) {
		if (v) params.set(k, v);
		else params.delete(k);
	}
	return params.size ? `?${params}` : '';
}

// The rows a bulk action applies to: ticked, and shown now. A row that a live update takes out
// of the filter is left out until it is shown again.
export function pickedMonitors<T extends Pick<Summary, 'id'>>(shown: T[], ticked: number[]): T[] {
	return shown.filter((m) => ticked.includes(m.id));
}

type Failure = components['schemas']['BulkFailure'];

// Names of the monitors a bulk action failed on, together per reason.
export function failuresByReason(
	failed: Failure[],
	targets: { id: number; name: string }[]
): { reason: Failure['reason']; names: string[] }[] {
	return [...new Set(failed.map((f) => f.reason))].map((reason) => ({
		reason,
		names: targets
			.filter((m) => failed.some((f) => f.id === m.id && f.reason === reason))
			.map((m) => m.name)
	}));
}

// After a filter change: what it hides is unticked, so it does not come back ticked later.
export function tickedAfterFilter(shown: Pick<Summary, 'id'>[], ticked: number[]): number[] {
	return pickedMonitors(shown, ticked).map((m) => m.id);
}

// After an action: its monitors are unticked, except those worth another try. A row ticked
// while it ran stays ticked.
export function tickedAfterAction(ticked: number[], acted: number[], retry: number[]): number[] {
	return ticked.filter((id) => !acted.includes(id) || retry.includes(id));
}

// What to type before a bulk delete: the name of a single monitor, as in its own delete
// dialog, or how many there are.
export function deleteConfirmation(targets: { name: string }[]): string {
	return targets.length === 1 ? targets[0].name : String(targets.length);
}

// Why a bulk request as a whole did not work. no_answer: the server may have done it all the
// same. refused: nothing was changed.
export type BulkProblem = { kind: 'no_answer' | 'channel_gone' | 'refused'; detail?: string };

// status is undefined when no response arrived. No problem to name (a 500, an expired login):
// undefined.
export function bulkProblem(
	status: number | undefined,
	body?: components['schemas']['Problem']
): BulkProblem | undefined {
	// 502 to 504 come from a proxy that gave up on the server.
	if (!status || (status >= 502 && status <= 504)) return { kind: 'no_answer' };
	if (status !== 422) return undefined;
	const errors = body?.errors ?? [];
	if (errors.some((e) => e.field.startsWith('notificationIds.'))) return { kind: 'channel_gone' };
	return { kind: 'refused', detail: errors.map((e) => `${e.field}: ${e.message}`).join(', ') };
}
