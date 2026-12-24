import assert from 'node:assert/strict';
import { test } from 'node:test';
import { outageTrend, ramTrend, sparkPath } from './trend.ts';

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

void test('outageTrend keeps the day before out of the hourly bars', () => {
	const times = [0.5, 0.6, 23.5, 24.5, 30, 47.9].map((h) => now - h * HOUR);
	const r = outageTrend(times, now, true, now - 72 * HOUR);
	assert.equal(r.hours.length, 24);
	assert.equal(r.hours[23], 2);
	assert.equal(r.hours[0], 1);
	assert.equal(r.count, 3);
	assert.equal(r.delta, 0);
});

void test('outageTrend gives no change when the list is cut off or monitoring is new', () => {
	const times = [1, 30].map((h) => now - h * HOUR);
	assert.equal(outageTrend(times, now, false, now - 72 * HOUR).delta, null);
	assert.equal(outageTrend(times, now, true, now - 10 * HOUR).delta, null);
	assert.equal(outageTrend(times, now, true, now - 72 * HOUR).delta, 0);
	assert.equal(outageTrend(times, now, true, now - 47.9 * HOUR).delta, 0);
	assert.equal(outageTrend(times, now, true, Infinity).delta, null);
});

void test('sparkPath scales to the box and draws flat data as a middle line', () => {
	assert.equal(sparkPath([0, 10, 5], 100, 20), 'M0.0 20.0 L50.0 0.0 L100.0 10.0');
	assert.equal(sparkPath([7, 7], 100, 20), 'M0.0 10.0 L100.0 10.0');
	assert.equal(sparkPath([7], 100, 20), '');
});

void test('outageTrend counts an outage stamped ahead of this clock in the newest hour', () => {
	const r = outageTrend([now + 60_000], now, true, now - 72 * HOUR);
	assert.equal(r.hours[23], 1);
	assert.equal(r.count, 1);
});

void test('outageTrend puts the 24 and 48 hour edges in the day before and outside', () => {
	const r = outageTrend([now - 24 * HOUR, now - 48 * HOUR], now, true, now - 72 * HOUR);
	assert.equal(r.count, 0);
	assert.equal(r.delta, -1);
});

void test('ramTrend takes the reading nearest to 24 hours ago, within 30 minutes', () => {
	assert.equal(ramTrend([at(24.4, 10), at(24.1, 40), at(0, 50)], 100, now).delta, 10);
	assert.equal(ramTrend([at(24.6, 10), at(0, 50)], 100, now).delta, null);
});
