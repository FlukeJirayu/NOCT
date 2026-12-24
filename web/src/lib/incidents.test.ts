import assert from 'node:assert/strict';
import { test } from 'node:test';
import { appendPage, durationParts, mergeIncidents } from './incidents.ts';

// strings.ts reads the language from <html> when it loads.
Object.assign(globalThis, { document: { documentElement: { lang: 'en' } } });
const { t } = await import('./strings.ts');

const MINUTE = 60;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

void test('a duration has its two largest units, without zeros', () => {
	const text = (s: number) => t.incidents.duration(durationParts(s));
	assert.equal(text(0), '0 s');
	assert.equal(text(-5), '0 s');
	assert.equal(text(59.9), '59 s');
	assert.equal(text(MINUTE), '1 min');
	assert.equal(text(3 * MINUTE + 20), '3 min 20 s');
	assert.equal(text(HOUR), '1 h');
	assert.equal(text(HOUR + 59), '1 h');
	assert.equal(text(2 * HOUR + 5 * MINUTE + 30), '2 h 5 min');
	assert.equal(text(DAY - 1), '23 h 59 min');
	assert.equal(text(DAY + 3 * HOUR), '1 d 3 h');
	assert.equal(text(400 * DAY + 5 * MINUTE), '400 d');
});

const at = (id: number, minute: number, ongoing = false) => ({
	id,
	startedAt: new Date(Date.UTC(2026, 11, 24, 12, minute)).toISOString(),
	ongoing
});
const all = () => true;
const ids = (list: { id: number }[]) => list.map((i) => i.id);

void test('a live update adds a new incident on top and replaces one that changed', () => {
	const list = [at(3, 30, true), at(2, 20), at(1, 10)];
	const next = mergeIncidents(list, [at(4, 40, true), at(3, 30)], all, true);
	assert.deepEqual(ids(next), [4, 3, 2, 1]);
	assert.equal(next[1].ongoing, false);
});

void test('a live update keeps the order of incidents that started together', () => {
	assert.deepEqual(ids(mergeIncidents([at(5, 10), at(3, 10)], [at(4, 10)], all, false)), [5, 4, 3]);
});

void test('a live update takes out what the filter no longer allows', () => {
	const ongoing = (i: { ongoing: boolean }) => i.ongoing;
	const list = [at(3, 30, true), at(2, 20, true)];
	assert.deepEqual(ids(mergeIncidents(list, [at(3, 30), at(1, 10)], ongoing, false)), [2]);
});

void test('a live update leaves older incidents to their page', () => {
	const list = [at(3, 30), at(2, 20)];
	assert.deepEqual(ids(mergeIncidents(list, [at(1, 10)], all, true)), [3, 2]);
	assert.deepEqual(ids(mergeIncidents(list, [at(1, 10)], all, false)), [3, 2, 1]);
	assert.deepEqual(ids(mergeIncidents([], [at(1, 10)], all, false)), [1]);
});

void test('a page adds no incident twice', () => {
	assert.deepEqual(ids(appendPage([at(3, 30), at(2, 20)], [at(2, 20), at(1, 10)])), [3, 2, 1]);
});
