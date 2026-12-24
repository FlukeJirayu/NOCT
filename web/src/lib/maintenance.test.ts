import assert from 'node:assert/strict';
import { test } from 'node:test';

// strings.ts reads the language from <html> when it loads.
Object.assign(globalThis, { document: { documentElement: { lang: 'en' } } });
process.env.TZ = 'Asia/Bangkok'; // the reader's clock
const { coverText, nextStart, nextText, scheduleText, toLocalInput, untilText, weekdays } =
	await import('./maintenance.ts');

const weekly = (over: Partial<Parameters<typeof nextStart>[0]>) => ({
	type: 'weekly' as const,
	days: ['sun' as const],
	startTime: '02:30',
	durationMinutes: 60,
	timeZone: 'UTC',
	...over
});
const at = (iso: string) => Date.parse(iso);

void test('the next start of a weekly window follows daylight saving', () => {
	const next = (timeZone: string, now: string, over = {}) =>
		nextStart(weekly({ timeZone, ...over }), at(now));
	// Berlin and New York skip 02:30; the window starts when the clocks change.
	assert.equal(next('Europe/Berlin', '2027-03-27T12:00:00Z'), '2027-03-28T01:00:00.000Z');
	assert.equal(next('America/New_York', '2027-03-13T12:00:00Z'), '2027-03-14T07:00:00.000Z');
	// They show 02:30 (01:30 in New York) twice; the window starts the first time.
	assert.equal(next('Europe/Berlin', '2027-10-30T12:00:00Z'), '2027-10-31T00:30:00.000Z');
	assert.equal(
		next('America/New_York', '2027-11-06T12:00:00Z', { startTime: '01:30' }),
		'2027-11-07T05:30:00.000Z'
	);
	// Sydney changes the other way round; Lord Howe by half an hour.
	assert.equal(next('Australia/Sydney', '2027-10-02T00:00:00Z'), '2027-10-02T16:00:00.000Z');
	assert.equal(next('Australia/Sydney', '2027-04-03T00:00:00Z'), '2027-04-03T15:30:00.000Z');
	assert.equal(
		next('Australia/Lord_Howe', '2027-10-02T00:00:00Z', { startTime: '02:15' }),
		'2027-10-02T15:30:00.000Z'
	);
	assert.equal(next('Asia/Bangkok', '2027-01-01T00:00:00Z'), '2027-01-02T19:30:00.000Z');
});

void test('the next start is after now, up to a week away, and not after the end date', () => {
	const s = weekly({});
	assert.equal(nextStart(s, at('2027-01-03T02:29:59Z')), '2027-01-03T02:30:00.000Z');
	assert.equal(nextStart(s, at('2027-01-03T02:30:00Z')), '2027-01-10T02:30:00.000Z');
	assert.equal(nextStart({ ...s, endDate: '2027-01-09' }, at('2027-01-03T02:30:00Z')), null);
	assert.equal(
		nextStart({ ...s, endDate: '2027-01-10' }, at('2027-01-03T02:30:00Z')),
		'2027-01-10T02:30:00.000Z'
	);
	assert.equal(nextStart({ ...s, days: [] }), null);
	assert.equal(nextStart({ ...s, timeZone: 'Not/AZone' }), null);
});

void test('schedules in words', () => {
	const now = at('2026-12-25T05:00:00Z');
	assert.equal(scheduleText(weekly({})), 'Every Sunday 02:30–03:30 UTC');
	assert.equal(
		scheduleText(weekly({ days: ['sun', 'mon'], startTime: '23:30', durationMinutes: 90 })),
		'Every Monday and Sunday 23:30–01:00 (next day) UTC'
	);
	assert.equal(
		scheduleText(weekly({ days: ['fri', 'mon', 'wed'], endDate: '2026-12-31' })),
		'Every Monday, Wednesday and Friday 02:30–03:30 UTC, until 31 Dec 2026'
	);
	assert.equal(scheduleText(weekly({ days: weekdays })), 'Every day 02:30–03:30 UTC');
	const once = { type: 'once' as const, startsAt: '2026-12-25T19:00:00Z' };
	assert.equal(
		scheduleText({ ...once, endsAt: '2026-12-25T20:00:00Z' }, now),
		'26 Dec, 02:00–03:00'
	);
	assert.equal(
		scheduleText({ ...once, endsAt: '2026-12-26T20:00:00Z' }, now),
		'26 Dec, 02:00 – 27 Dec, 03:00'
	);
	assert.match(scheduleText({ ...once, endsAt: '2026-12-25T20:00:00Z' }, at('2027-02-01')), /2026/);
});

void test('the next start is on the reader’s clock and says so when the zone’s differs', () => {
	const now = at('2026-12-25T05:00:00Z');
	const next = '2026-12-26T19:00:00Z';
	assert.equal(nextText(next, 'Asia/Bangkok', now), 'next: 27 Dec, 02:00');
	assert.equal(nextText(next, 'Asia/Ho_Chi_Minh', now), 'next: 27 Dec, 02:00'); // the same clock
	assert.equal(nextText(next, undefined, now), 'next: 27 Dec, 02:00');
	assert.equal(nextText(next, 'UTC', now), 'next: 27 Dec, 02:00 your time');
	assert.equal(nextText(next, 'Not/AZone', now), 'next: 27 Dec, 02:00 your time');
	assert.equal(untilText('2026-12-25T07:05:00Z', now), '14:05');
	assert.equal(untilText(next, now), '27 Dec, 02:00');
	assert.equal(toLocalInput(at(next)), '2026-12-27T02:00');
});

void test('what a window covers', () => {
	const items = ['api', 'web', 'db', 'cache'].map((name, i) => ({
		id: i + 1,
		name,
		tags: i < 2 ? ['prod'] : []
	}));
	const monitors = (...monitorIds: number[]) => ({ type: 'monitors' as const, monitorIds });
	assert.equal(coverText({ type: 'all' }, items), 'covers all monitors (4)');
	assert.equal(coverText({ type: 'tag', tag: 'prod' }, items), 'covers 2 monitors tagged #prod');
	assert.equal(coverText({ type: 'tag', tag: 'x' }, items), 'covers 0 monitors tagged #x');
	assert.equal(coverText(monitors(2, 1), items), 'covers api, web');
	assert.equal(coverText(monitors(1, 2, 3, 4), items), 'covers 4 monitors');
	assert.equal(coverText(monitors(), items), 'covers no monitors');
});
