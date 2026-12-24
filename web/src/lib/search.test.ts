import assert from 'node:assert/strict';
import { test } from 'node:test';
import { searchItems } from './search.ts';

type Item = { name: string; others?: string[]; problem?: number };
const names = (items: Item[], q: string) =>
	searchItems(items, q, (x) => ({ others: [], ...x })).map((x) => x.name);

void test('a name that starts with the text is first, then one that contains it, then the rest', () => {
	const items = [
		{ name: 'Blog', others: ['https://shop.test'], problem: 0 },
		{ name: 'Old shop', problem: 0 },
		{ name: 'Shop up', problem: 2 },
		{ name: 'Shop down', problem: 0 },
		{ name: 'Other' }
	];
	assert.deepEqual(names(items, ' SHOP '), ['Shop down', 'Shop up', 'Old shop', 'Blog']);
});

void test('every word must match, in any field and any order', () => {
	const items = [
		{ name: 'API', others: ['https://api.test', 'prod', 'http'] },
		{ name: 'API staging', others: ['staging'] },
		{ name: 'Prod API' }
	];
	assert.deepEqual(names(items, 'api prod'), ['Prod API', 'API']);
	assert.deepEqual(names(items, 'api nothing'), []);
	// Words must not match across two fields.
	assert.deepEqual(names([{ name: 'x', others: ['ab', 'cd'] }], 'bc'), []);
});

void test('Thai matches inside a word, and accents match in either form', () => {
	const items = [{ name: 'ระบบร้านค้าหลัก' }, { name: 'ร้านค้า' }, { name: 'คลังสินค้า' }];
	assert.deepEqual(names(items, 'ร้านค้า'), ['ร้านค้า', 'ระบบร้านค้าหลัก']);
	assert.deepEqual(names(items, 'ค้า'), ['ระบบร้านค้าหลัก', 'ร้านค้า', 'คลังสินค้า']);
	assert.deepEqual(names([{ name: 'Café' }], 'CAFE\u0301'), ['Café']);
});

void test('the language of the browser does not change what matches', (t) => {
	t.mock.method(String.prototype, 'toLocaleLowerCase', function (this: string) {
		return this.replaceAll('I', 'ı').replaceAll('İ', 'i').toLowerCase(); // as in Turkish
	});
	assert.deepEqual(names([{ name: 'ISTANBUL API' }], 'istanbul api'), ['ISTANBUL API']);
	assert.deepEqual(names([{ name: 'istanbul' }], 'ISTANBUL'), ['istanbul']);
	assert.deepEqual(names([{ name: 'İzmir' }, { name: 'ılık' }], 'IZMİR'), ['İzmir']);
	assert.deepEqual(names([{ name: 'İzmir' }, { name: 'ılık' }], 'ılık'), ['ılık']);
});

void test('Thai sara am matches in either form', () => {
	const split = 'น\u0e49\u0e4d\u0e32'; // tone mark, then the two halves
	assert.deepEqual(names([{ name: 'ถังน้ำ' }], split), ['ถังน้ำ']);
	assert.deepEqual(names([{ name: 'น\u0e4d\u0e49\u0e32' }], 'น้ำ'), ['น\u0e4d\u0e49\u0e32']);
	assert.deepEqual(names([{ name: 'ท\u0e4d\u0e32งาน' }], 'ทำ'), ['ท\u0e4d\u0e32งาน']);
});

void test('without text everything is kept, problems first', () => {
	const items = [
		{ name: 'up', problem: 2 },
		{ name: 'down', problem: 0 }
	];
	assert.deepEqual(names(items, '  '), ['down', 'up']);
});

void test('2,000 monitors take a few milliseconds', () => {
	const items = Array.from({ length: 2000 }, (_, i) => ({
		name: `${i % 2 ? 'ร้านค้า' : 'Service'} ${i}`,
		others: [`https://service-${i}.example.test/health`, 'prod', 'web', 'http'],
		problem: i % 5
	}));
	names(items, 'warm up');
	const times = ['s', 'service 19', 'ร้าน', 'prod http', 'nothing'].map((q) => {
		const start = performance.now();
		names(items, q);
		return performance.now() - start;
	});
	// Far above the usual time, so that a busy machine does not fail it.
	assert.ok(Math.max(...times) < 50, `took ${times.map((x) => x.toFixed(1)).join(', ')} ms`);
});
