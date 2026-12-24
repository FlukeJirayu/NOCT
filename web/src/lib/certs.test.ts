import assert from 'node:assert/strict';
import { test } from 'node:test';
import { expiringCerts } from './certs.ts';

const now = Date.parse('2026-06-15T12:00:00Z');
const HOUR = 3_600_000;
const cert = (hours: number | null, status: 'up' | 'down' | 'paused' = 'up') => ({
	status,
	certExpiresAt: hours === null ? null : new Date(now + hours * HOUR).toISOString()
});
const days = (...items: ReturnType<typeof cert>[]) => expiringCerts(items, now).map((c) => c.days);

void test('certificates are listed from 21 whole days before they expire', () => {
	assert.deepEqual(days(cert(22 * 24)), []);
	assert.deepEqual(days(cert(22 * 24 - 1)), [21]);
	assert.deepEqual(days(cert(1)), [0]);
});

void test('an expired certificate stays in the list, also when its monitor is down', () => {
	assert.deepEqual(days(cert(-1, 'down')), [-1]);
	assert.deepEqual(days(cert(-24 * 30)), [-30]);
});

void test('the soonest is first; no certificate and paused monitors are left out', () => {
	assert.deepEqual(
		days(cert(24 * 9), cert(null), cert(24 * 2), cert(24, 'paused'), cert(-48), cert(24 * 90)),
		[-2, 2, 9]
	);
	assert.deepEqual(days(), []);
});
