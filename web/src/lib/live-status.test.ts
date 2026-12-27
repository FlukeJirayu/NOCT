import assert from 'node:assert/strict';
import { test } from 'node:test';
import { countStatuses, liveKind, problemsOf } from './live-status.ts';

const kind = (statuses: string[], s: Partial<Parameters<typeof liveKind>[0]> = {}) =>
	liveKind({
		live: true,
		paused: false,
		failed: false,
		first: false,
		healthy: true,
		lostMs: 0,
		silentMs: 0,
		counts: countStatuses(statuses),
		...s
	});

void test('live data: the worst state wins', () => {
	assert.equal(kind([]), 'none');
	assert.equal(kind(['up', 'paused']), 'up');
	assert.equal(kind(['paused']), 'idle');
	assert.equal(kind(['up', 'paused', 'maintenance']), 'maintenance');
	assert.equal(kind(['maintenance', 'pending']), 'warning');
	assert.equal(kind(['maintenance', 'down']), 'down');
	assert.equal(kind(['up', 'pending']), 'warning');
	assert.equal(kind(['up', 'pending', 'down']), 'down');
});

void test('a status this page does not know is a warning, not up', () => {
	assert.equal(kind(['up', 'new-status']), 'warning');
	assert.equal(countStatuses(['up', 'new-status']).filter, 'new-status');
});

void test('unknown is named as unknown, after down and warnings, and is never up', () => {
	assert.equal(kind(['up', 'unknown']), 'unknown');
	assert.equal(kind(['maintenance', 'unknown']), 'unknown');
	assert.equal(kind(['unknown', 'pending']), 'warning');
	assert.equal(kind(['unknown', 'down']), 'down');
	assert.equal(countStatuses(['up', 'unknown']).filter, 'unknown');

	const counts = countStatuses(['up', 'unknown', 'down', 'unknown', 'unknown']);
	assert.equal(counts.warning, 0);
	assert.equal(counts.unknown, 3);
	assert.deepEqual(problemsOf(counts), ['down', 'unknown']);
	assert.deepEqual(problemsOf(countStatuses(['unknown', 'pending', 'down'])), [
		'down',
		'warning',
		'unknown'
	]);
	assert.deepEqual(problemsOf(countStatuses(['up', 'paused', 'maintenance'])), []);
});

void test('counts, and the status to list for them', () => {
	const mixed = countStatuses(['down', 'pending', 'down', 'paused', 'up']);
	assert.deepEqual(mixed, {
		total: 5,
		active: 4,
		down: 2,
		warning: 1,
		unknown: 0,
		maintenance: 0,
		filter: 'down'
	});
	assert.equal(countStatuses(['pending', 'pending']).filter, 'pending');
	assert.equal(countStatuses(['pending', 'unknown']).filter, null);
	assert.equal(countStatuses(['up']).filter, null);
	assert.equal(countStatuses(['up', 'maintenance']).filter, 'maintenance');
	assert.equal(countStatuses(['maintenance', 'pending']).filter, 'pending');
});

void test('without live data it never says up, whatever the last data was', () => {
	for (const statuses of [[], ['up'], ['down']]) {
		assert.equal(kind(statuses, { live: false }), 'reconnecting');
		assert.equal(kind(statuses, { live: false, lostMs: 29_999 }), 'reconnecting');
		assert.equal(kind(statuses, { live: false, lostMs: 30_000 }), 'disconnected');
		assert.equal(kind(statuses, { live: false, paused: true, lostMs: 90_000 }), 'paused');
	}
});

void test('a paused tab whose fetches fail has lost the server', () => {
	const paused = { live: false, paused: true, failed: true };
	assert.equal(kind(['up'], { ...paused, lostMs: 29_999 }), 'reconnecting');
	assert.equal(kind(['up'], { ...paused, lostMs: 30_000 }), 'disconnected');
	assert.equal(kind(['up'], { ...paused, healthy: false, lostMs: 30_000 }), 'disconnected');
});

void test('the first connection is not a reconnection', () => {
	assert.equal(kind([], { live: false, first: true }), 'connecting');
	assert.equal(kind([], { live: false, first: true, lostMs: 30_000 }), 'disconnected');
});

void test('a stream is live until it is silent for a minute, two pings and a bit', () => {
	assert.equal(kind(['up'], { silentMs: 59_999 }), 'up');
	assert.equal(kind(['up'], { silentMs: 60_000 }), 'reconnecting');
});

void test('a server that does not record checks is never up, and its counts are old', () => {
	for (const statuses of [[], ['up'], ['down'], ['paused']])
		assert.equal(kind(statuses, { healthy: false }), 'unhealthy');
	assert.equal(kind(['up'], { healthy: false, live: false, paused: true }), 'unhealthy');
	assert.equal(kind(['up'], { healthy: false, live: false }), 'reconnecting');
});
