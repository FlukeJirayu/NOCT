import assert from 'node:assert/strict';
import { test } from 'node:test';
import { logLevel, logsQuery, matchesLevel } from './logs.ts';

void test('logsQuery: tail sizes the live tail, a range asks for the most lines', () => {
	assert.equal(logsQuery(['web'], '200', ''), 'name=web&tail=200');
	assert.equal(logsQuery(['web', 'db'], '200', '6h'), 'name=web&name=db&tail=1000&since=6h');
});

void test('logLevel reads the level word, whole words only', () => {
	assert.equal(logLevel('level=ERROR msg="db down"'), 'error');
	assert.equal(logLevel('panic: nil map'), 'error');
	assert.equal(logLevel('WARNING: slow query'), 'warn');
	assert.equal(logLevel('GET /errors 200'), '');
	assert.equal(logLevel('listening on :8080'), '');
});

void test('matchesLevel: warn keeps warnings and errors, error keeps errors only', () => {
	assert.equal(matchesLevel('info ok', 'all'), true);
	assert.equal(matchesLevel('info ok', 'warn'), false);
	assert.equal(matchesLevel('warn: disk', 'warn'), true);
	assert.equal(matchesLevel('error: disk', 'warn'), true);
	assert.equal(matchesLevel('warn: disk', 'error'), false);
	assert.equal(matchesLevel('fatal: disk', 'error'), true);
});
