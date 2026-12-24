import assert from 'node:assert/strict';
import { test } from 'node:test';
import { returnPath } from './return-path.ts';

void test('returnPath keeps pages of the app, with their query', () => {
	for (const base of ['/', '/noct/'])
		for (const page of [
			'',
			'?q=1',
			'monitors/42',
			'monitors/42/',
			'monitors?status=down',
			'monitors/new?container=a&name=%E0%B8%81%20b&u=https%3A%2F%2Fexample.com',
			'containers/shop-web_1.x',
			'login-help'
		])
			assert.equal(returnPath(base + page, base), base + page);
});

void test('returnPath falls back to the overview for anything else', () => {
	const hostile = [
		null,
		'',
		'monitors/42',
		'https://example.com',
		'https:example.com',
		'HTTPS://example.com/noct/',
		'javascript:alert(1)',
		'data:text/html,x',
		'//example.com',
		'///example.com',
		'//example.com/noct/',
		'//[',
		'/\\example.com',
		'\\\\example.com',
		'\\/example.com',
		'/\t/example.com',
		'/\n/example.com',
		'\t//example.com',
		' //example.com',
		'/%2Fexample.com',
		'/%2f%2fexample.com',
		'/%5Cexample.com',
		'/%252Fexample.com',
		'%2F%2Fexample.com',
		'/%09/example.com',
		'/.//example.com',
		'/..//example.com',
		'/@example.com',
		'/user:pw@example.com'
	];
	for (const next of hostile) {
		assert.equal(returnPath(next, '/'), '/', JSON.stringify(next));
		assert.equal(returnPath(next, '/noct/'), '/noct/', JSON.stringify(next));
	}
	for (const base of ['/', '/noct/'])
		for (const rest of [
			'/example.com',
			'\\example.com',
			'../../example.com',
			'..',
			'./monitors',
			'%2e%2e/admin',
			'monitors//42',
			'monitors/4\n2',
			'monitors?q=\n1',
			'monitors#x',
			'login',
			'login/',
			'login?next=%2Fmonitors',
			'api',
			'api/v1/auth/me',
			'api/v1/monitors?limit=1',
			'./login'
		])
			assert.equal(returnPath(base + rest, base), base, JSON.stringify(base + rest));
});

void test('returnPath stays inside the sub-path', () => {
	for (const next of [
		'/',
		'/monitors/42',
		'/noct',
		'/noctevil/x',
		'/other/noct/',
		'/noct/../other'
	])
		assert.equal(returnPath(next, '/noct/'), '/noct/', next);
});
