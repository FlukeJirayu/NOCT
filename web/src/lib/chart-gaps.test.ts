import assert from 'node:assert/strict';
import { test } from 'node:test';
import { checkSpacing, failedBand, lonePoints, pointAt, withGaps } from './chart-gaps.ts';

// Times in minutes. `run` is a check every `step` from a to b, both included.
const run = (a: number, b: number, step = 1) =>
	Array.from({ length: Math.round((b - a) / step) + 1 }, (_, i) => a + i * step);
const axisOf = (times: number[], step = 1) => withGaps(times, checkSpacing(times, step));
// The unbroken pieces of the line, as [first, last] time.
function pieces(times: number[], step = 1) {
	const { xs, src } = axisOf(times, step);
	const out: [number, number][] = [];
	xs.forEach((x, i) => {
		if (src[i] === null) return;
		if (i === 0 || src[i - 1] === null) out.push([x, x]);
		else out[out.length - 1][1] = x;
	});
	return out;
}

void test('a hole gets an empty time one step inside both ends', () => {
	assert.deepEqual(axisOf([0, 1, 2, 12, 13]), {
		xs: [0, 1, 2, 3, 11, 12, 13],
		src: [0, 1, 2, null, null, 3, 4]
	});
	assert.deepEqual(axisOf([]), { xs: [], src: [] });
	assert.deepEqual(axisOf([5]), { xs: [5], src: [0] });
});

void test('a late check is not a hole up to 2.5 steps', () => {
	assert.equal(pieces([...run(0, 10), ...run(12.4, 20.4)]).length, 1);
	assert.equal(pieces([...run(0, 10), ...run(12.6, 20.6)]).length, 2);
	// Rollups: the same in steps of 10 minutes.
	assert.equal(pieces([...run(0, 100, 10), ...run(124, 204, 10)], 10).length, 1);
	assert.equal(pieces([...run(0, 100, 10), ...run(126, 206, 10)], 10).length, 2);
});

void test('a lone check does not join the holes beside it', () => {
	const joined = (before: number, after: number) =>
		pieces([...run(0, 300, 10), 300 + before, ...run(300 + before + after, 900, 10)], 10);
	assert.deepEqual(joined(120, 120), [
		[0, 300],
		[420, 420],
		[540, 900]
	]);
	assert.deepEqual(joined(60, 300), [
		[0, 300],
		[360, 360],
		[660, 900]
	]);
});

void test('the first and the last check may stand alone', () => {
	assert.deepEqual(pieces([...run(0, 30), 50]), [
		[0, 30],
		[50, 50]
	]);
	assert.deepEqual(pieces([0, ...run(20, 40)]), [
		[0, 0],
		[20, 40]
	]);
});

void test('a changed check interval is not a hole', () => {
	assert.equal(pieces([...run(0, 30), ...run(35, 60, 5)], 5).length, 1);
	assert.equal(pieces([...run(0, 30, 5), ...run(31, 60)], 1).length, 1);
	// Three or more equal gaps read as a longer interval, not as holes.
	assert.equal(pieces([...run(0, 9), 19, 29, 39, ...run(49, 59)]).length, 1);
});

void test('lonePoints finds values that no line reaches', () => {
	assert.deepEqual(lonePoints([5, null, 1, 2, null, 0, null, null, 7]), [0, 5, 8]);
	assert.deepEqual(lonePoints([3]), [0]);
	assert.deepEqual(lonePoints([]), []);
	const { src } = axisOf([...run(0, 30), 50]);
	assert.deepEqual(lonePoints(src), [src.length - 1]);
});

const LEAST = 0.1;
const band = (times: number[], i: number, step: number, to: number) => {
	const { xs, src } = axisOf(times, step);
	return failedBand(xs, src.indexOf(i), step, to, LEAST);
};

void test('a failed check is shaded until the next check', () => {
	assert.deepEqual(band(run(0, 59), 30, 1, 59.5), [30, 31]);
	// 20 second retries of a monitor checked every 5 minutes, then down every 5 minutes.
	const retries = [0, 5, 10, 10.25, 10.5, 15, 20];
	assert.deepEqual(
		[2, 3, 4, 5].map((i) => band(retries, i, 5, 21)),
		[
			[10, 10.25],
			[10.25, 10.5],
			[10.5, 15],
			[15, 20]
		]
	);
});

void test('an outage after the interval grew has no white in between', () => {
	const times = [...run(0, 30), ...run(35, 60, 5)];
	for (let i = 31; i < times.length - 1; i++)
		assert.equal(band(times, i, 5, 62)[1], band(times, i + 1, 5, 62)[0]);
});

void test('the shade stops at a hole and at the end of the chart', () => {
	assert.deepEqual(band([...run(0, 10), ...run(40, 50)], 10, 1, 51), [10, 11]);
	assert.deepEqual(band(run(0, 59), 59, 1, 59.5), [59, 59.5]);
	assert.deepEqual(band(run(0, 59), 59, 1, 90), [59, 60]);
});

void test('the shade is never too narrow to see', () => {
	assert.deepEqual(failedBand([0, 0.01, 1], 0, 1, 2, LEAST), [0, 0.1]);
	// The newest check, a moment ago.
	assert.deepEqual(failedBand([0, 1.99], 1, 1, 2, LEAST), [1.9, 2]);
});

void test('a hole and the space outside the data have no point', () => {
	const axis = axisOf([1, 2, 3, 10, 11]);
	assert.equal(pointAt(axis, 1, 2.2, 0.1), 1);
	assert.equal(pointAt(axis, 3, 5, 0.1), null);
	// Close to a point beside the hole.
	assert.equal(pointAt(axis, 3, 3.6, 0.7), 2);
	assert.equal(pointAt(axis, 4, 9.4, 0.7), 5);
	assert.equal(pointAt(axis, 4, 9.2, 0.7), null);
	assert.equal(pointAt(axis, 0, 0.2, 0.1), 0);
	assert.equal(pointAt(axis, 0, -0.2, 0.1), null);
	assert.equal(pointAt(axis, 6, 11.8, 0.1), 6);
	assert.equal(pointAt(axis, 6, 12.2, 0.1), null);
	assert.equal(pointAt(axis, 6, 12.2, 2), 6);
	// One point: only `reach` counts.
	assert.equal(pointAt(axisOf([1]), 0, 1.05, 0.1), 0);
	assert.equal(pointAt(axisOf([1]), 0, 1.2, 0.1), null);
});
