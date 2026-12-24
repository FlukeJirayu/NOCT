import assert from 'node:assert/strict';
import { test } from 'node:test';
import { maxFileBytes, parseConfiguration } from './configuration.ts';

void test('an export is read, anything else gets its own message', () => {
	const file = { noct: { format: 1 }, monitors: [], notifications: [] };
	assert.deepEqual(parseConfiguration(JSON.stringify(file)), { file });
	for (const [text, problem] of [
		['', 'notJson'],
		['SQLite format 3', 'notJson'],
		['null', 'notExport'],
		['[]', 'notExport'],
		['"noct"', 'notExport'],
		['{"noct":null}', 'notExport'],
		['{"noct":{"format":"1"}}', 'notExport'],
		['{"noct":{"format":2}}', 'format'],
		['ก'.repeat(maxFileBytes / 3 + 1), 'tooLarge']
	]) {
		assert.deepEqual(parseConfiguration(text), { problem }, text.slice(0, 40));
	}
});
