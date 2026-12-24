import assert from 'node:assert/strict';
import { test } from 'node:test';
import { certDaysLeft, certText, expiringCerts } from './certs.ts';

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

void test('the age of an expired certificate counts full days', async () => {
	const texts = async (lang: string) => {
		Object.assign(globalThis, { document: { documentElement: { lang } } }); // strings.ts reads it
		const path = `./strings.ts?${lang}`;
		const { t } = (await import(path)) as typeof import('./strings.ts');
		return [-1 / 60, -23, -25, -49, 23, 25].map((hours) => {
			const days = certDaysLeft(cert(hours).certExpiresAt!, now);
			return [certText(days, t.overview.cert), certText(days, t.detail.expiry)];
		});
	};
	assert.deepEqual(await texts('en'), [
		['Certificate expired today', 'Expired today'],
		['Certificate expired today', 'Expired today'],
		['Certificate expired 1 day ago', 'Expired 1 day ago'],
		['Certificate expired 2 days ago', 'Expired 2 days ago'],
		['Certificate expires in under a day', 'in under a day'],
		['Certificate expires in 1 day', 'in 1 day']
	]);
	assert.deepEqual(await texts('th'), [
		['cert หมดอายุแล้ววันนี้', 'หมดอายุแล้ววันนี้'],
		['cert หมดอายุแล้ววันนี้', 'หมดอายุแล้ววันนี้'],
		['cert หมดอายุแล้ว 1 วัน', 'หมดอายุแล้ว 1 วัน'],
		['cert หมดอายุแล้ว 2 วัน', 'หมดอายุแล้ว 2 วัน'],
		['cert จะหมดอายุภายใน 24 ชั่วโมง', 'ภายใน 24 ชั่วโมง'],
		['cert จะหมดอายุในอีก 1 วัน', 'อีก 1 วัน']
	]);
});
