import assert from 'node:assert/strict';
import { test } from 'node:test';
import { tooltipPosition } from './chart-tooltip.ts';

const plot = { width: 400, height: 200 };
const box = { width: 100, height: 60 };
const at = (left: number, top: number, b = box) => tooltipPosition(plot, { left, top }, b);

void test('the tooltip sits right of and below the cursor', () => {
	assert.deepEqual(at(0, 0), { left: 12, top: 12 });
	assert.deepEqual(at(200, 50), { left: 212, top: 62 });
});

void test('the tooltip flips to the left near the right edge', () => {
	assert.deepEqual(at(288, 50), { left: 300, top: 62 });
	assert.deepEqual(at(289, 50), { left: 177, top: 62 });
	assert.deepEqual(at(400, 50), { left: 288, top: 62 });
});

void test('the tooltip stays inside the bottom edge', () => {
	assert.equal(at(200, 200).top, 140);
	assert.equal(at(200, 20, { width: 100, height: 300 }).top, 0);
});

void test('the tooltip stays at the left edge when neither side has room', () => {
	assert.equal(at(200, 50, { width: 250, height: 60 }).left, 0);
	assert.equal(at(10, 50, { width: 500, height: 60 }).left, 0);
	assert.equal(at(390, 50, { width: 500, height: 60 }).left, 0);
});
