import assert from 'node:assert/strict';
import { test } from 'node:test';
import { containerKind, filterContainers } from './containers.ts';

void test('containerKind keeps red out: stopped is paused, struggling is pending', () => {
	assert.equal(containerKind({ state: 'running' }), 'up');
	assert.equal(containerKind({ state: 'running', health: 'healthy' }), 'up');
	assert.equal(containerKind({ state: 'running', health: 'unhealthy' }), 'pending');
	assert.equal(containerKind({ state: 'running', health: 'starting' }), 'pending');
	assert.equal(containerKind({ state: 'restarting' }), 'pending');
	for (const state of ['exited', 'created', 'paused', 'dead'])
		assert.equal(containerKind({ state }), 'paused');
});

void test('filterContainers combines search, state and project', () => {
	const items = [
		{ name: 'shop-web-1', image: 'nginx:1.27', project: 'shop', state: 'running' },
		{ name: 'shop-db-1', image: 'postgres:17', project: 'shop', state: 'exited' },
		{ name: 'blog-web-1', image: 'nginx:1.27', project: 'blog', state: 'restarting' },
		{ name: 'cron', image: 'alpine', project: '', state: 'running' }
	];
	const names = (f: Parameters<typeof filterContainers>[1]) =>
		filterContainers(items, f).map((c) => c.name);
	assert.deepEqual(names({ q: '', kind: null }), ['shop-web-1', 'shop-db-1', 'blog-web-1', 'cron']);
	assert.deepEqual(names({ q: ' NGINX ', kind: null }), ['shop-web-1', 'blog-web-1']);
	assert.deepEqual(names({ q: '', kind: 'paused' }), ['shop-db-1']);
	assert.deepEqual(names({ q: '', kind: 'pending' }), ['blog-web-1']);
	assert.deepEqual(names({ q: '', kind: null, project: 'shop' }), ['shop-web-1', 'shop-db-1']);
	assert.deepEqual(names({ q: '', kind: null, project: '' }), ['cron']);
	assert.deepEqual(names({ q: 'web', kind: 'up', project: 'shop' }), ['shop-web-1']);
});
