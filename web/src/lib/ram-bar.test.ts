import assert from 'node:assert/strict';
import { test } from 'node:test';
import { keepSlots, partStyle, ramSegments } from './ram-bar.ts';

const list = (...sizes: number[]) => sizes.map((usedBytes, i) => ({ name: `c${i}`, usedBytes }));
const host = (totalBytes: number, usedBytes: number) => ({ totalBytes, usedBytes });
const segments = (c: ReturnType<typeof list>, h: ReturnType<typeof host> | null) =>
	ramSegments(c, h, keepSlots([], c));
const brief = (s: ReturnType<typeof ramSegments>['parts']) =>
	s.map((p) => [p.name || p.kind, p.bytes]);

void test('ramSegments shows four containers, the others, the rest of the host and free', () => {
	const s = segments(list(20, 10, 8, 5, 3, 2), host(100, 60)).parts;
	assert.deepEqual(brief(s), [
		['c0', 20],
		['c1', 10],
		['c2', 8],
		['c3', 5],
		['others', 5],
		['outside', 12],
		['free', 40]
	]);
	assert.deepEqual(
		s.map((p) => p.share),
		[20, 10, 8, 5, 5, 12, 40]
	);
	assert.equal(new Set(s.map((p) => p.color)).size, 7);
});

void test('ramSegments leaves out the others with four containers or fewer', () => {
	assert.deepEqual(brief(segments(list(20, 10), host(100, 50)).parts), [
		['c0', 20],
		['c1', 10],
		['outside', 20],
		['free', 50]
	]);
});

void test('ramSegments without containers shows the host alone', () => {
	assert.deepEqual(brief(segments([], host(100, 50)).parts), [
		['outside', 50],
		['free', 50]
	]);
	assert.deepEqual(segments([], null).parts, []);
});

void test('ramSegments without a host compares the containers', () => {
	const s = segments(list(30, 10), null).parts;
	assert.deepEqual(
		s.map((p) => [p.name, p.share]),
		[
			['c0', 75],
			['c1', 25]
		]
	);
});

void test('ramSegments keeps a tiny container as its own part', () => {
	const s = segments(list(500, 1), host(1000, 600)).parts;
	assert.deepEqual(s[1], {
		kind: 'container',
		name: 'c1',
		color: 'bg-chart-2',
		bytes: 1,
		share: 0.1
	});
});

void test('ramSegments keeps the real sizes when containers exceed the host total', () => {
	const { parts, approximate } = segments(list(6, 2), host(4, 3));
	assert.deepEqual(brief(parts), [
		['c0', 6],
		['c1', 2],
		['free', 1]
	]);
	assert.ok(Math.abs(parts.reduce((n, p) => n + p.share, 0) - 100) < 1e-9);
	assert.equal(approximate, true);
});

void test('ramSegments takes free from the host when containers exceed its used RAM', () => {
	const { parts, approximate } = segments(list(4, 3), host(16, 5));
	assert.deepEqual(brief(parts), [
		['c0', 4],
		['c1', 3],
		['free', 11]
	]);
	assert.equal(approximate, true);
});

void test('ramSegments is exact when containers use all of the used RAM', () => {
	assert.equal(segments(list(3, 2), host(16, 5)).approximate, false);
	assert.equal(segments(list(3, 2), null).approximate, false);
});

void test('ramSegments leaves out containers that use nothing', () => {
	assert.deepEqual(segments(list(0, 0), null).parts, []);
});

void test('keepSlots keeps the colour of a container when the ranking changes', () => {
	const [a, b, c, d, e] = list(5, 4, 3, 2, 1);
	const first = keepSlots([], [a, b, c, d, e]);
	assert.deepEqual(first, ['c0', 'c1', 'c2', 'c3']);
	assert.deepEqual(keepSlots(first, [b, a, d, c, e]), first);
	assert.deepEqual(keepSlots(first, [e, b, a, d, c]), ['c0', 'c1', 'c4', 'c3']);
	const color = (order: typeof first, name: string) =>
		ramSegments([b, a], null, order).parts.find((p) => p.name === name)?.color;
	assert.equal(color(first, 'c0'), 'bg-chart-1');
	assert.equal(color(first, 'c1'), 'bg-chart-2');
});

void test('keepSlots remembers a container that is gone until its slot is needed', () => {
	const [a, b, c] = list(3, 2, 1);
	assert.deepEqual(keepSlots(['c0', 'c1'], []), ['c0', 'c1']);
	assert.deepEqual(keepSlots(['c0', 'c1'], [c, b]), ['c0', 'c1', 'c2']);
	assert.deepEqual(keepSlots(['c0', 'x', 'y', 'z'], [a, b]), ['c0', 'c1', 'y', 'z']);
});

void test('partStyle keeps the smallest part visible', () => {
	assert.match(partStyle(0.1), /min-width: 4px/);
	assert.match(partStyle(25), /^width: 25%/);
});
