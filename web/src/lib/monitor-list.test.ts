import assert from 'node:assert/strict';
import { test } from 'node:test';
import { filterMonitors } from './monitor-list.ts';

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
