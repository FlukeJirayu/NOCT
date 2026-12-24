import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	bulkProblem,
	deleteConfirmation,
	failuresByReason,
	filterMonitors,
	hasStatus,
	inOrder,
	isProblem,
	nextSort,
	noFilters,
	pickedMonitors,
	pinnedShown,
	shownStatus,
	sortMonitors,
	tickedAfterAction,
	tickedAfterFilter,
	viewFromUrl,
	viewToUrl
} from './monitor-list.ts';

void test('filterMonitors combines search, status, tag and not alerting', () => {
	const items: Parameters<typeof filterMonitors>[0] = [
		{
			name: 'Shop',
			target: 'https://shop.test',
			type: 'http',
			status: 'up',
			tags: ['web'],
			recent: [],
			alerts: 'ok',
			pinned: true,
			maintenance: null
		},
		{
			name: 'Blog',
			target: 'https://blog.test',
			type: 'http',
			status: 'up',
			tags: ['web'],
			recent: [],
			alerts: 'none',
			pinned: false,
			maintenance: null
		},
		{
			name: 'API',
			target: 'https://api.test',
			type: 'http',
			status: 'down',
			tags: ['web'],
			recent: [],
			alerts: 'failing',
			pinned: false,
			maintenance: null
		},
		{
			name: 'DB',
			target: 'db.test:5432',
			type: 'tcp',
			status: 'down',
			tags: [],
			recent: [],
			alerts: 'none',
			pinned: false,
			maintenance: null
		},
		{
			name: 'Old',
			target: 'https://old.test',
			type: 'http',
			status: 'paused',
			tags: [],
			recent: [],
			alerts: 'none',
			pinned: false,
			maintenance: null
		}
	];
	const all = { q: '', status: null, type: null, tag: null, notAlerting: false, pinned: false };
	const names = (f: Partial<Parameters<typeof filterMonitors>[1]>) =>
		filterMonitors(items, { ...all, ...f }).map((m) => m.name);
	assert.deepEqual(names({}), ['Shop', 'Blog', 'API', 'DB', 'Old']);
	assert.deepEqual(names({ notAlerting: true }), ['Blog', 'API', 'DB']);
	assert.deepEqual(names({ notAlerting: true, status: 'down' }), ['API', 'DB']);
	assert.deepEqual(names({ notAlerting: true, status: 'down', tag: 'web' }), ['API']);
	assert.deepEqual(names({ pinned: true }), ['Shop']);
	assert.deepEqual(names({ pinned: true, status: 'down' }), []);
	assert.deepEqual(names({ type: 'tcp' }), ['DB']);
	assert.deepEqual(names({ type: 'http', status: 'down' }), ['API']);
	assert.deepEqual(names({ notAlerting: true, q: ' BLOG.test ' }), ['Blog']);
	assert.deepEqual(names({ notAlerting: true, q: 'shop' }), []);
	assert.deepEqual(names({ q: 'web api' }), ['API']); // a tag and a name
	assert.deepEqual(names({ q: 'tcp' }), ['DB']);
	assert.deepEqual(names({ notAlerting: true, status: 'paused' }), []);
});

void test('shownStatus: a check that Docker did not answer hides the last status', () => {
	const beats = (...s: ('up' | 'down' | 'unknown')[]) =>
		s.map((status) => ({ status, time: '2026-01-01T00:00:00Z' }));
	assert.equal(shownStatus({ status: 'up', recent: beats('up', 'unknown') }), 'unknown');
	assert.equal(shownStatus({ status: 'down', recent: beats('down', 'unknown') }), 'unknown');
	assert.equal(shownStatus({ status: 'up', recent: beats('unknown', 'up') }), 'up');
	assert.equal(shownStatus({ status: 'paused', recent: beats('unknown') }), 'paused');
	assert.equal(shownStatus({ status: 'maintenance', recent: beats('unknown') }), 'maintenance');
	assert.equal(shownStatus({ status: 'pending', recent: [] }), 'pending');
	const m = {
		name: 'web',
		target: 'web',
		type: 'docker' as const,
		status: 'up' as const,
		recent: beats('unknown')
	};
	const items = [{ ...m, tags: [], alerts: 'ok' as const, pinned: false, maintenance: null }];
	const f = { q: '', type: null, tag: null, notAlerting: false, pinned: false };
	assert.equal(filterMonitors(items, { ...f, status: 'unknown' }).length, 1);
	assert.equal(filterMonitors(items, { ...f, status: 'up' }).length, 0);
});

void test('unknown is a problem: it is listed above maintenance and every monitor that is up', () => {
	const row = (
		name: string,
		status: 'up' | 'down' | 'pending' | 'maintenance' | 'paused',
		last = status
	) => ({
		pinned: false,
		name,
		status,
		recent: [{ status: last, time: '2026-01-01T00:00:00Z' }],
		lastResponseMs: null,
		uptime24h: null
	});
	const unknown = { ...row('u', 'up'), recent: [{ status: 'unknown' as const, time: '' }] };
	const pinned = { ...row('p', 'up'), pinned: true };
	const rows = [
		row('a', 'up'),
		pinned,
		row('b', 'paused'),
		row('m', 'maintenance'),
		unknown,
		row('y', 'pending'),
		row('z', 'down')
	];
	const sorted = sortMonitors(rows, null, 'en');
	assert.deepEqual(
		sorted.map((m) => m.name),
		['z', 'y', 'u', 'm', 'p', 'a', 'b']
	);
	assert.deepEqual(sorted.map(isProblem), [true, true, true, false, false, false, false]);
});

void test('pickedMonitors applies an action only to rows that are shown', () => {
	const rows: (Parameters<typeof filterMonitors>[0][number] & { id: number })[] = [
		{
			id: 1,
			name: 'Shop',
			target: 'a',
			type: 'http',
			status: 'up',
			tags: [],
			recent: [],
			alerts: 'none',
			pinned: false,
			maintenance: null
		},
		{
			id: 2,
			name: 'Blog',
			target: 'b',
			type: 'http',
			status: 'down',
			tags: [],
			recent: [],
			alerts: 'none',
			pinned: false,
			maintenance: null
		},
		{
			id: 3,
			name: 'API',
			target: 'c',
			type: 'http',
			status: 'down',
			tags: [],
			recent: [],
			alerts: 'ok',
			pinned: false,
			maintenance: null
		}
	];
	const all = { q: '', status: null, type: null, tag: null, notAlerting: false, pinned: false };
	const ids = (ticked: number[], f: { status?: 'down' }) =>
		pickedMonitors(filterMonitors(rows, { ...all, ...f }), ticked).map((m) => m.id);

	// Select all shown under a filter, then widen it: only those rows stay selected.
	const shown = filterMonitors(rows, { ...all, notAlerting: true }).map((m) => m.id);
	assert.deepEqual(shown, [1, 2]);
	assert.deepEqual(ids(shown, {}), [1, 2]);
	// Narrow it: a hidden row is not acted on.
	assert.deepEqual(ids(shown, { status: 'down' }), [2]);
	// A live update keeps the selection; a deleted monitor leaves it.
	rows[1] = { ...rows[1], status: 'up' };
	assert.deepEqual(ids(shown, {}), [1, 2]);
	rows.splice(1, 1);
	assert.deepEqual(ids(shown, {}), [1]);
});

type Row = Parameters<typeof sortMonitors>[0][number] & { id: number };
const row = (id: number, name: string, over: Partial<Row> = {}): Row => ({
	id,
	name,
	status: 'up',
	recent: [],
	lastResponseMs: null,
	uptime24h: null,
	pinned: false,
	...over
});
const sorted = (rows: Row[], sort: Parameters<typeof sortMonitors>[1], locale = 'en-GB') =>
	sortMonitors(rows, sort, locale).map((m) => m.id);

void test('the default order is problems first, then by name with numbers in order', () => {
	const rows = [
		row(1, 'web 10'),
		row(2, 'old', { status: 'paused' }),
		row(3, 'web 9'),
		row(4, 'api', { status: 'maintenance' }),
		row(5, 'db', { status: 'down' }),
		row(6, 'cron', { status: 'pending' })
	];
	assert.deepEqual(sorted(rows, null), [5, 6, 4, 3, 1, 2]);
	assert.deepEqual(sorted(rows, { key: 'status', dir: 'asc' }), [5, 6, 4, 3, 1, 2]);
	assert.deepEqual(sorted(rows, { key: 'status', dir: 'desc' }), [3, 1, 4, 6, 5, 2]);
	assert.deepEqual(rows[0].id, 1); // the input is not reordered
});

void test('the default order is down, pending, maintenance, pinned, then the rest', () => {
	const pinned = true;
	const rows = [
		row(1, 'a'),
		row(2, 'b', { status: 'paused' }),
		row(3, 'y', { pinned, status: 'paused' }),
		row(4, 'z', { pinned }),
		row(5, 'x', { pinned }),
		row(6, 'd', { status: 'pending' }),
		row(7, 'e', { pinned, status: 'pending' }),
		row(8, 'm', { status: 'down' }),
		row(9, 'n', { pinned, status: 'down' }),
		row(10, 'x', { pinned })
	];
	const failing = row(11, 'a', { status: 'maintenance' });
	assert.deepEqual(sorted([...rows, failing], null), [8, 9, 6, 7, 11, 5, 10, 4, 3, 1, 2]);
	assert.deepEqual(sorted(rows, null), [8, 9, 6, 7, 5, 10, 4, 3, 1, 2]);
	// A pin that goes down moves up, and nothing else changes place.
	const down = rows.map((m) => (m.id === 4 ? { ...m, status: 'down' as const } : m));
	assert.deepEqual(sorted(down, null), [8, 9, 4, 6, 7, 5, 10, 3, 1, 2]);
	// An order that was asked for is only that.
	assert.deepEqual(sorted(rows, { key: 'name', dir: 'asc' }), [1, 6, 7, 8, 9, 5, 10, 4, 2, 3]);
	assert.deepEqual(sorted(rows, { key: 'status', dir: 'desc' }), [1, 5, 10, 4, 6, 7, 8, 9, 2, 3]);
});

void test('the short list of pins is by name, and never leaves out a problem', () => {
	const ids = (rows: Row[]) => pinnedShown(rows, 'en-GB').shown.map((m) => m.id);
	const few = [
		row(1, 'b', { pinned: true, status: 'down' }),
		row(2, 'a', { pinned: true }),
		row(3, 'c')
	];
	assert.deepEqual(ids(few), [2, 1]);
	const many = Array.from({ length: 30 }, (_, i) => row(i, `web ${i}`, { pinned: true }));
	assert.deepEqual(ids(many), [0, 1, 2, 3, 4, 5, 6, 7]);
	many[29].status = 'down';
	assert.deepEqual(ids(many), [0, 1, 2, 3, 4, 5, 6, 29]);
	assert.equal(pinnedShown(many, 'en-GB').total, 30);
	assert.deepEqual(pinnedShown([row(1, 'a')], 'en-GB'), { shown: [], total: 0 });
});

void test('no data, then paused, come last in both directions', () => {
	const rows = [
		row(1, 'paused', { status: 'paused', uptime24h: 50, lastResponseMs: 5 }),
		row(2, 'no data'),
		row(3, 'b', { uptime24h: 100, lastResponseMs: 0 }),
		row(4, 'a', { uptime24h: 100, lastResponseMs: 30 }),
		row(5, 'c', { uptime24h: 0, lastResponseMs: 200 })
	];
	// Equal ones stay A to Z when the direction changes.
	assert.deepEqual(sorted(rows, { key: 'uptime', dir: 'asc' }), [5, 4, 3, 2, 1]);
	assert.deepEqual(sorted(rows, { key: 'uptime', dir: 'desc' }), [4, 3, 5, 2, 1]);
	assert.deepEqual(sorted(rows, { key: 'response', dir: 'asc' }), [3, 4, 5, 2, 1]);
	assert.deepEqual(sorted(rows, { key: 'response', dir: 'desc' }), [5, 4, 3, 2, 1]);
	assert.deepEqual(sorted(rows, { key: 'name', dir: 'desc' }), [2, 5, 3, 4, 1]);
});

void test('names sort by language, and the same name keeps its order', () => {
	// By code point เ (a leading vowel) would come after every consonant.
	const thai = [row(1, 'ฮอนด้า'), row(2, 'เกม'), row(3, 'ขนม'), row(4, 'กล้อง')];
	assert.deepEqual(sorted(thai, { key: 'name', dir: 'asc' }, 'th-TH'), [4, 2, 3, 1]);
	assert.deepEqual(sorted(thai, { key: 'name', dir: 'desc' }, 'th-TH'), [1, 3, 2, 4]);
	const same = [row(7, 'web'), row(3, 'web'), row(5, 'web')];
	assert.deepEqual(sorted(same, { key: 'name', dir: 'asc' }), [7, 3, 5]);
	assert.deepEqual(sorted(same, { key: 'name', dir: 'desc' }), [7, 3, 5]);
});

void test('sorting 500 monitors fits in a frame', () => {
	const rows = Array.from({ length: 500 }, (_, i) =>
		row(i, `บริการ ${(i * 7919) % 500}`, { uptime24h: i % 5 ? 100 : null })
	);
	const runs = Array.from({ length: 10 }, () => {
		const start = performance.now();
		sortMonitors(rows, { key: 'uptime', dir: 'desc' }, 'th-TH');
		return performance.now() - start;
	});
	assert.ok(Math.min(...runs) < 16, `${Math.min(...runs)} ms`);
});

void test('a held list keeps its order, with new values and without deleted monitors', () => {
	const now = [row(1, 'a'), row(3, 'c', { status: 'down' }), row(4, 'new')];
	assert.deepEqual(inOrder(now, [3, 2, 1]), [now[1], now[0]]);
});

void test('a header click goes ascending, descending, default', () => {
	const asc = nextSort(null, 'uptime');
	assert.deepEqual(asc, { key: 'uptime', dir: 'asc' });
	const desc = nextSort(asc, 'uptime');
	assert.deepEqual(desc, { key: 'uptime', dir: 'desc' });
	assert.equal(nextSort(desc, 'uptime'), null);
	assert.deepEqual(nextSort(desc, 'name'), { key: 'name', dir: 'asc' });
	// The default is status ascending already, so its first click reverses it.
	const last = nextSort(null, 'status');
	assert.deepEqual(last, { key: 'status', dir: 'desc' });
	assert.equal(nextSort(last, 'status'), null);
	assert.equal(nextSort(desc, 'status'), null);
});

void test('the view survives the URL, and unknown values fall back', () => {
	const read = (q: string) => viewFromUrl(new URLSearchParams(q));
	const none = { ...noFilters, sort: null };
	assert.deepEqual(read('status=down'), { ...none, status: 'down' });
	assert.deepEqual(
		read('status=broken&type=ftp&alerts=x&pinned=yes&tag=&sort=size&dir=desc'),
		none
	);
	assert.deepEqual(read('sort=name&dir=up'), { ...none, sort: { key: 'name', dir: 'asc' } });
	assert.deepEqual(read('sort=status&dir=asc'), none);
	const view: ReturnType<typeof read> = {
		q: 'a&b ร้าน',
		status: 'up',
		type: 'tcp',
		tag: '#1 [x]',
		notAlerting: true,
		pinned: true,
		sort: { key: 'uptime', dir: 'desc' }
	};
	assert.deepEqual(read(viewToUrl('', view)), view);
	assert.equal(viewToUrl('?status=down&x=1', { ...none, q: ' ' }), '?x=1');
	assert.equal(viewToUrl('?status=down&sort=name&dir=asc', none), '');
});

void test('failuresByReason names the monitors, also those no longer in the list', () => {
	const targets = [
		{ id: 1, name: 'Shop' },
		{ id: 2, name: 'Blog' },
		{ id: 3, name: 'API' }
	];
	assert.deepEqual(failuresByReason([], targets), []);
	assert.deepEqual(
		failuresByReason(
			[
				{ id: 3, reason: 'not_found' },
				{ id: 2, reason: 'error' },
				{ id: 1, reason: 'not_found' }
			],
			targets
		),
		[
			{ reason: 'not_found', names: ['Shop', 'API'] },
			{ reason: 'error', names: ['Blog'] }
		]
	);
});

void test('changing a filter unticks what it hides', () => {
	assert.deepEqual(tickedAfterFilter([{ id: 2 }, { id: 3 }], [1, 2]), [2]);
	assert.deepEqual(tickedAfterFilter([], [1, 2]), []);
});

void test('an action unticks its monitors, except failed ones and those ticked meanwhile', () => {
	assert.deepEqual(tickedAfterAction([1, 2, 3], [1, 2, 3], []), []);
	assert.deepEqual(tickedAfterAction([1, 2, 3], [1, 2, 3], [2]), [2]);
	assert.deepEqual(tickedAfterAction([1, 2, 9], [1, 2], []), [9]);
	assert.deepEqual(tickedAfterAction([1], [1, 2], [2]), []); // unticked while it ran
});

void test('a bulk delete is confirmed with the name of one monitor or the count', () => {
	assert.equal(deleteConfirmation([{ name: 'Shop ' }]), 'Shop ');
	assert.equal(deleteConfirmation([{ name: 'Shop' }, { name: 'Blog' }]), '2');
});

void test('bulkProblem tells no answer from a refusal', () => {
	const refused = (field: string) => ({
		type: 'about:blank',
		title: 'Validation failed',
		status: 422,
		errors: [{ field, message: 'why' }]
	});
	assert.deepEqual(bulkProblem(undefined), { kind: 'no_answer' });
	assert.deepEqual(bulkProblem(504), { kind: 'no_answer' });
	assert.deepEqual(bulkProblem(422, refused('notificationIds.0')), { kind: 'channel_gone' });
	assert.deepEqual(bulkProblem(422, refused('ids')), { kind: 'refused', detail: 'ids: why' });
	assert.equal(bulkProblem(500), undefined);
});

void test('the maintenance filter also shows a monitor that passes its checks in a window', () => {
	const span = { startsAt: '', until: '', windowId: 1, name: 'w' };
	const items = [
		{ status: 'up' as const, recent: [], maintenance: { ...span, active: true } },
		{ status: 'up' as const, recent: [], maintenance: { ...span, active: false } }, // starts later
		{ status: 'maintenance' as const, recent: [], maintenance: { ...span, active: true } },
		{ status: 'up' as const, recent: [], maintenance: null }
	];
	assert.deepEqual(
		items.map((m) => hasStatus(m, 'maintenance')),
		[true, false, true, false]
	);
	assert.deepEqual(
		items.map((m) => hasStatus(m, 'up')),
		[true, true, false, true]
	);
});
