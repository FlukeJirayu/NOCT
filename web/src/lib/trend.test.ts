import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	ramTrend,
	responseScale,
	sparkPath,
	sparkRange,
	splitPartial,
	uptimeScale,
	verdict
} from './trend.ts';

const HOUR = 3_600_000;
const now = Date.parse('2026-12-24T12:00:00Z');
const at = (hoursAgo: number, usedBytes: number) => ({
	time: new Date(now - hoursAgo * HOUR).toISOString(),
	usedBytes
});

void test('ramTrend compares now with the reading 24 hours ago', () => {
	const r = ramTrend([at(30, 10), at(24, 50), at(12, 60), at(0, 53)], 100, now);
	assert.deepEqual(r.values, [60, 53]);
	assert.equal(r.delta, 3);
});

void test('ramTrend gives no change with less than a day of history', () => {
	assert.equal(ramTrend([at(5, 40), at(0, 50)], 100, now).delta, null);
	assert.equal(ramTrend([], 100, now).delta, null);
});

void test('sparkPath scales to the box and draws flat data as a middle line', () => {
	assert.equal(sparkPath([0, 10, 5], 100, 20), 'M0.0 20.0 L50.0 0.0 L100.0 10.0');
	assert.equal(sparkPath([7, 7], 100, 20), 'M0.0 10.0 L100.0 10.0');
	assert.equal(sparkPath([7], 100, 20), '');
});

void test('ramTrend takes the reading nearest to 24 hours ago, within 30 minutes', () => {
	assert.equal(ramTrend([at(24.4, 10), at(24.1, 40), at(0, 50)], 100, now).delta, 10);
	assert.equal(ramTrend([at(24.6, 10), at(0, 50)], 100, now).delta, null);
});

void test('sparkPath leaves a gap for null and draws a lone value as a dot', () => {
	assert.equal(
		sparkPath([null, 0, 10, null, 5, null], 100, 20),
		'M20.0 20.0 L40.0 0.0 M80.0 10.0 h0'
	);
	assert.equal(sparkPath([null, 7, null], 100, 20), '');
});

void test('sparkRange skips null instead of reading it as 0', () => {
	assert.deepEqual(sparkRange([null, 80, null, 120]), { min: 80, max: 120 });
	assert.equal(sparkRange([null, 80]), null);
	assert.equal(sparkRange([]), null);
});

void test('verdict reads a change by which direction is better', () => {
	assert.equal(verdict(-12, 'lower'), 'better');
	assert.equal(verdict(12, 'lower'), 'worse');
	assert.equal(verdict(-0.3, 'higher'), 'worse');
	assert.equal(verdict(0.3, 'higher'), 'better');
	assert.equal(verdict(0, 'higher'), 'same');
	assert.equal(verdict(-0, 'lower'), 'same');
});

void test('uptimeScale keeps a tiny dip tiny and reaches the bottom at 95 or the lowest value', () => {
	assert.deepEqual(uptimeScale({ min: 99.99, max: 100 }), { min: 95, max: 100 });
	assert.deepEqual(uptimeScale({ min: 40, max: 98 }), { min: 40, max: 100 });
	assert.equal(
		sparkPath([100, 99.99, 95], 100, 20, uptimeScale({ min: 95, max: 100 })),
		'M0.0 0.0 L50.0 0.0 L100.0 20.0'
	);
});

void test('responseScale centres a steady line and leaves a wide range alone', () => {
	assert.deepEqual(responseScale({ min: 190, max: 200 }), { min: 175, max: 215 });
	assert.deepEqual(responseScale({ min: 100, max: 300 }), { min: 100, max: 300 });
	assert.deepEqual(responseScale({ min: 0, max: 1 }), { min: 0, max: 5 });
});

void test('splitPartial keeps a partial point out of the line and of its lowest value', () => {
	const values = [70, 99, 98, 99, 60];
	const { full, rest } = splitPartial(values, [true, false, false, false, true]);
	assert.deepEqual(full, [null, 99, 98, 99, null]);
	assert.deepEqual(rest, [70, 99, null, 99, 60]);
	assert.deepEqual(sparkRange(full), { min: 98, max: 99 });
});
