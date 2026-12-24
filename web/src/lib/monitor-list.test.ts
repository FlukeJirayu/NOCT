import assert from 'node:assert/strict';
import { test } from 'node:test';
import { failuresByReason, filterMonitors, pickedMonitors } from './monitor-list.ts';

void test('filterMonitors combines search, status, tag and not alerting', () => {
	const items: Parameters<typeof filterMonitors>[0] = [
		{ name: 'Shop', target: 'https://shop.test', status: 'up', tags: ['web'], alerts: 'ok' },
		{ name: 'Blog', target: 'https://blog.test', status: 'up', tags: ['web'], alerts: 'none' },
		{ name: 'API', target: 'https://api.test', status: 'down', tags: ['web'], alerts: 'failing' },
		{ name: 'DB', target: 'db.test:5432', status: 'down', tags: [], alerts: 'none' },
		{ name: 'Old', target: 'https://old.test', status: 'paused', tags: [], alerts: 'none' }
	];
	const all = { q: '', status: null, tag: null, notAlerting: false };
	const names = (f: Partial<Parameters<typeof filterMonitors>[1]>) =>
		filterMonitors(items, { ...all, ...f }).map((m) => m.name);
	assert.deepEqual(names({}), ['Shop', 'Blog', 'API', 'DB', 'Old']);
	assert.deepEqual(names({ notAlerting: true }), ['Blog', 'API', 'DB']);
	assert.deepEqual(names({ notAlerting: true, status: 'down' }), ['API', 'DB']);
	assert.deepEqual(names({ notAlerting: true, status: 'down', tag: 'web' }), ['API']);
	assert.deepEqual(names({ notAlerting: true, q: ' BLOG.test ' }), ['Blog']);
	assert.deepEqual(names({ notAlerting: true, q: 'shop' }), []);
	assert.deepEqual(names({ notAlerting: true, status: 'paused' }), []);
});

void test('pickedMonitors applies an action only to rows that are shown', () => {
	const rows: (Parameters<typeof filterMonitors>[0][number] & { id: number })[] = [
		{ id: 1, name: 'Shop', target: 'a', status: 'up', tags: [], alerts: 'none' },
		{ id: 2, name: 'Blog', target: 'b', status: 'down', tags: [], alerts: 'none' },
		{ id: 3, name: 'API', target: 'c', status: 'down', tags: [], alerts: 'ok' }
	];
	const all = { q: '', status: null, tag: null, notAlerting: false };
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
