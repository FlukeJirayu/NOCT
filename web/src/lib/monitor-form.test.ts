import assert from 'node:assert/strict';
import { test } from 'node:test';
import { emptyForm, formField, fromMonitor, toInput } from './monitor-form.ts';

const metric = {
	url: 'http://gpu-exporter:9835/metrics',
	metric: 'gpu_free_bytes',
	labels: { gpu: '0', path: 'a=b=c', empty: '' },
	aggregate: 'min' as const,
	op: 'lt' as const,
	threshold: 0
};

void test('a metric monitor keeps its config through the form', () => {
	const input = toInput({ ...emptyForm(), name: 'gpu', type: 'metric' });
	const monitor = { ...input, metric, status: 'up' } as unknown as Parameters<
		typeof fromMonitor
	>[0];
	assert.deepEqual(toInput(fromMonitor(monitor)).metric, metric);
});

void test('label lines are trimmed and never dropped', () => {
	const labels = ' gpu = 0 \n\nuuid\n__proto__=x';
	const got = toInput({ ...emptyForm(), type: 'metric', labels }).metric?.labels;
	assert.deepEqual(Object.entries(got ?? {}), [
		['gpu', '0'],
		['uuid', ''],
		['__proto__', 'x']
	]);
});

void test('an empty metric threshold is not sent as 0', () => {
	assert.equal(
		toInput({ ...emptyForm(), type: 'metric', threshold: null }).metric?.threshold,
		null
	);
});

void test('formField maps metric errors to their inputs', () => {
	assert.equal(formField('metric.metric'), 'metric');
	assert.equal(formField('metric.labels.gpu'), 'labels');
	assert.equal(formField('metric.threshold'), 'threshold');
	assert.equal(formField('metric'), 'form');
});
