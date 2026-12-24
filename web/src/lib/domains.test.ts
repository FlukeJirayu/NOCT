import assert from 'node:assert/strict';
import { test } from 'node:test';
import { expiringDomains } from './domains.ts';

type Monitor = Parameters<typeof expiringDomains>[0][number];

const monitor = (id: number, domain: string | null, daysLeft: number | null, status = 'up') =>
	({
		id,
		name: `m${id}`,
		status,
		domain: domain && {
			name: domain,
			state: daysLeft === null ? 'no_rdap' : 'ok',
			daysLeft,
			expiresAt:
				daysLeft === null
					? null
					: new Date(Date.UTC(2027, 0, 1) + daysLeft * 86_400_000).toISOString()
		}
	}) as Monitor;

void test('each expiring domain is listed once, soonest first', () => {
	const got = expiringDomains([
		monitor(1, 'example.com', 10),
		monitor(2, 'example.net', -3),
		monitor(3, 'example.com', 10),
		monitor(4, 'example.org', 31),
		monitor(5, 'example.in.th', 30),
		monitor(6, 'example.co.th', null),
		monitor(7, null, null),
		monitor(8, 'example.com.au', 1, 'paused')
	]);
	assert.deepEqual(
		got.map((d) => [d.name, d.monitors.map((m) => m.id)]),
		[
			['example.net', [2]],
			['example.com', [1, 3]],
			['example.in.th', [5]]
		]
	);
});
