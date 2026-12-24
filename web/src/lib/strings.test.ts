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
