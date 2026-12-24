import assert from 'node:assert/strict';
import { test } from 'node:test';

// strings.ts reads the language from <html> when it loads.
Object.assign(globalThis, { document: { documentElement: { lang: 'en' } } });
const { t } = await import('./strings.ts');

void test('bulk texts count monitors correctly', () => {
	assert.equal(t.bulk.deleteTitle(1), 'Delete 1 monitor?');
	assert.equal(t.bulk.deleteTitle(20), 'Delete 20 monitors?');
	assert.equal(t.bulk.attachTitle(1), 'Attach channels to 1 monitor');
	assert.equal(t.bulk.attachTitle(20), 'Attach channels to 20 monitors');
	assert.equal(t.bulk.result(20, 0), '20 done');
	assert.equal(t.bulk.result(18, 2), '18 done, 2 failed');
});

void test('overview texts name the range and the length of a point', () => {
	const { metrics, delta, outages } = t.overview;
	assert.equal(metrics.titled(metrics.uptime, t.detail.ranges['7d']), 'Uptime, 7 days');
	assert.equal(delta.basis(t.detail.ranges['30d']), 'vs previous 30 days');
	assert.deepEqual([1, 6, 24].map(metrics.per), ['per hour', 'per 6 hours', 'per day']);
	assert.equal(metrics.range('per day', '98%', '100%'), 'Per day: low 98% · high 100%');
	assert.equal(outages.sub(1, '2 h'), '1 monitor · longest 2 h');
	assert.equal(outages.sub(3, '2 h'), '3 monitors · longest 2 h');
});
