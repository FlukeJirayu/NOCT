import assert from 'node:assert/strict';
import { test } from 'node:test';
import { shortTime } from './short-time.ts';

const SECOND = 1000;
const MINUTE = 60 * SECOND;
const HOUR = 60 * MINUTE;
const now = Date.parse('2026-12-24T12:00:00Z');
const ago = (ms: number) => shortTime(new Date(now - ms).toISOString(), now);

void test('shortTime changes unit at a minute, an hour and a day', () => {
	assert.deepEqual(ago(0), { unit: 'now', n: 0 });
	assert.deepEqual(ago(59 * SECOND), { unit: 'now', n: 0 });
	assert.deepEqual(ago(60 * SECOND), { unit: 'minutes', n: 1 });
	assert.deepEqual(ago(59 * MINUTE), { unit: 'minutes', n: 59 });
	assert.deepEqual(ago(60 * MINUTE), { unit: 'hours', n: 1 });
	assert.deepEqual(ago(23 * HOUR), { unit: 'hours', n: 23 });
	assert.deepEqual(ago(24 * HOUR), { unit: 'days', n: 1 });
	assert.deepEqual(ago(5.9 * 24 * HOUR), { unit: 'days', n: 5 });
});

void test('shortTime calls a time ahead of this clock now', () => {
	assert.deepEqual(ago(-5 * MINUTE), { unit: 'now', n: 0 });
});

void test('shortTime gives null for an invalid date', () => {
	assert.equal(shortTime('not a date', now), null);
	assert.equal(shortTime('', now), null);
});
