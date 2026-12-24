import assert from 'node:assert/strict';
import { test } from 'node:test';
import { containerKind } from './containers.ts';

void test('containerKind keeps red out: stopped is paused, struggling is pending', () => {
	assert.equal(containerKind({ state: 'running' }), 'up');
	assert.equal(containerKind({ state: 'running', health: 'healthy' }), 'up');
	assert.equal(containerKind({ state: 'running', health: 'unhealthy' }), 'pending');
	assert.equal(containerKind({ state: 'running', health: 'starting' }), 'pending');
	assert.equal(containerKind({ state: 'restarting' }), 'pending');
	for (const state of ['exited', 'created', 'paused', 'dead'])
		assert.equal(containerKind({ state }), 'paused');
});
