import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	applyPreset,
	emptyForm,
	formField,
	fromMonitor,
	metricPresets,
	toInput
} from './monitor-form.ts';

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

const names = { temperature: 'GPU heat', freeVram: 'GPU VRAM', utilisation: 'GPU load' };

void test('each preset fills the metric fields and nothing else', () => {
	const f = { ...emptyForm(), type: 'metric' as const, labels: 'gpu=0', retries: 4 };
	const got = metricPresets.map((p) => {
		const filled = applyPreset(f, p.id, names);
		const { url, metric, op, threshold, aggregate, name } = filled;
		assert.deepEqual(filled, { ...f, url, metric, op, threshold, aggregate, name });
		assert.equal(name, names[p.kind]);
		return [url, metric, op, threshold, aggregate].join(' ');
	});
	const nvidia = 'http://nvidia-gpu-exporter:9835/metrics';
	const dcgm = 'http://dcgm-exporter:9400/metrics';
	assert.deepEqual(got, [
		`${nvidia} nvidia_smi_temperature_gpu gt 85 max`,
		`${nvidia} nvidia_smi_memory_free_bytes lt 1073741824 min`,
		`${nvidia} nvidia_smi_utilization_gpu_ratio gt 0.95 max`,
		`${dcgm} DCGM_FI_DEV_GPU_TEMP_CELSIUS gt 85 max`,
		`${dcgm} DCGM_FI_DEV_FB_FREE_BYTES lt 1073741824 min`,
		`${dcgm} DCGM_FI_DEV_GPU_UTIL_RATIO gt 0.95 max`,
		`${dcgm} DCGM_FI_DEV_GPU_TEMP gt 85 max`,
		`${dcgm} DCGM_FI_DEV_FB_FREE lt 1024 min`,
		`${dcgm} DCGM_FI_DEV_GPU_UTIL gt 95 max`
	]);
	assert.equal(new Set(metricPresets.map((p) => p.id)).size, metricPresets.length);
});

void test('a preset keeps a typed URL and name, and replaces those of another preset', () => {
	const first = applyPreset(emptyForm(), 'nvidia-temperature', names);
	const second = applyPreset(first, 'dcgm-free-vram', names);
	assert.equal(second.url, 'http://dcgm-exporter:9400/metrics');
	assert.equal(second.name, 'GPU VRAM');

	const typed = { ...first, url: 'http://gpu:1234/metrics', name: 'my gpu' };
	const kept = applyPreset(typed, 'dcgm-free-vram', names);
	assert.equal(kept.url, typed.url);
	assert.equal(kept.name, typed.name);
	assert.equal(kept.metric, 'DCGM_FI_DEV_FB_FREE_BYTES');
});

void test('no preset leaves the form as it is', () => {
	const f = emptyForm();
	assert.equal(applyPreset(f, '', names), f);
});
