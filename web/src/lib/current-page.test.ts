import assert from 'node:assert/strict';
import { test } from 'node:test';
import { isCurrentPage } from './current-page.ts';

const pages = ['', 'monitors', 'incidents', 'containers', 'status', 'status-page', 'settings'];

void test('isCurrentPage marks the one menu item a page belongs to, at the root and a sub-path', () => {
	for (const base of ['/', '/noct/'])
		for (const [path, want] of [
			['', ['']],
			['monitors', ['monitors']],
			['monitors/', ['monitors']],
			['monitors/1', ['monitors']],
			['monitors/1/', ['monitors']],
			['monitors/1/edit', ['monitors']],
			['monitors/new', ['monitors']],
			['containers/shop-web_1.x', ['containers']],
			['status', ['status']],
			['status/', ['status']],
			['status-page', ['status-page']],
			['status-page/', ['status-page']],
			['monitors-x', []],
			['monitors-x/1', []],
			['login', []]
		] as const)
			assert.deepEqual(
				pages.filter((p) => isCurrentPage(base + path, base + p)),
				want,
				base + path
			);
});

void test('isCurrentPage does not match a path outside the sub-path', () => {
	assert.equal(isCurrentPage('/monitors/1', '/noct/monitors'), false);
	assert.equal(isCurrentPage('/noct/monitors/1', '/monitors'), false);
});
