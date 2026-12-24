import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	applyPreset,
	emptyForm,
	formField,
	fromMonitor,
	hideUserInfo,
	labelProblem,
	metricPresets,
	pathProblem,
	toInput,
	withType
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

void test('a disk monitor keeps its config through the form', () => {
	const disk = { path: '/host', threshold: 85 };
	const input = toInput({ ...emptyForm(), name: 'root', type: 'disk' });
	assert.deepEqual(input.disk, { path: '/', threshold: 90 });
	const monitor = { ...input, disk, status: 'up' } as unknown as Parameters<typeof fromMonitor>[0];
	const got = toInput(fromMonitor(monitor));
	assert.deepEqual(got.disk, disk);
	assert.deepEqual(
		['http', 'tcp', 'ping', 'dns', 'push', 'docker', 'memory', 'metric'].filter((k) => k in got),
		[]
	);
	assert.equal(toInput({ ...emptyForm(), type: 'disk', path: ' /data ' }).disk?.path, '/data');
});

void test('the domain option is on for a new monitor and keeps its value for an existing one', () => {
	const input = toInput({ ...emptyForm(), name: 'site' });
	assert.equal(input.http?.domainExpiryAlert, true);
	for (const domainExpiryAlert of [true, false, undefined]) {
		const monitor = {
			...input,
			http: { ...input.http, domainExpiryAlert },
			status: 'up'
		} as unknown as Parameters<typeof fromMonitor>[0];
		assert.equal(toInput(fromMonitor(monitor)).http?.domainExpiryAlert, domainExpiryAlert ?? false);
	}
});

void test('pathProblem says why a path is refused', () => {
	for (const ok of ['/', ' /data ', '/mnt/my disk', '/' + '😀'.repeat(4095)])
		assert.equal(pathProblem(ok), null);
	assert.equal(pathProblem(''), 'start');
	assert.equal(pathProblem('data'), 'start');
	assert.equal(pathProblem('/a\tb'), 'control');
	assert.equal(pathProblem('/a\0b'), 'control');
	assert.equal(pathProblem('/' + 'a'.repeat(4096)), 'long');
});

void test('formField maps disk errors to their inputs', () => {
	assert.equal(formField('disk.path'), 'path');
	assert.equal(formField('disk.threshold'), 'threshold');
	assert.equal(formField('disk'), 'form');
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

void test('labelProblem finds a repeated name and a line that is not name=value', () => {
	for (const ok of ['', ' \n', 'gpu=0\n\n uuid = a=b ', 'empty=', 'a=1\n__proto__=1'])
		assert.equal(labelProblem(ok), null);
	assert.deepEqual(labelProblem('gpu=0\nuuid=x\n gpu =1'), { kind: 'duplicate', at: 'gpu' });
	assert.deepEqual(labelProblem('gpu=0\n uuid '), { kind: 'format', at: 'uuid' });
	assert.deepEqual(labelProblem(' = 0'), { kind: 'format', at: '= 0' });
});

void test('an empty metric threshold is not sent as 0', () => {
	assert.equal(
		toInput({ ...emptyForm(), type: 'metric', threshold: null }).metric?.threshold,
		null
	);
});

void test('the threshold starts empty for a metric and at 90 for memory and disk', () => {
	const metricForm = withType({ ...emptyForm(), name: 'gpu' }, 'metric');
	assert.deepEqual(metricForm, { ...emptyForm(), name: 'gpu', type: 'metric', threshold: null });
	assert.equal(withType({ ...metricForm, threshold: 5 }, 'memory').threshold, 90);
	assert.equal(withType(metricForm, 'disk').threshold, 90);
	assert.equal(applyPreset(metricForm, 'nvidia-temperature').threshold, 85);
});

void test('hideUserInfo removes only the user and password', () => {
	assert.equal(hideUserInfo('http://user:pass@host:9100/metrics'), 'http://host:9100/metrics');
	assert.equal(hideUserInfo('HTTPS://user:p@ss@[::1]?a=b@c'), 'HTTPS://[::1]?a=b@c');
	assert.equal(hideUserInfo('http://token@host'), 'http://host');
	for (const same of ['http://host:9100', 'http://host/a@b', 'http://host?x=a@b'])
		assert.equal(hideUserInfo(same), same);
});

void test('formField maps metric errors to their inputs', () => {
	assert.equal(formField('metric.metric'), 'metric');
	assert.equal(formField('metric.labels.gpu'), 'labels');
	assert.equal(formField('metric.threshold'), 'threshold');
	assert.equal(formField('metric'), 'form');
});

void test('each preset fills the metric fields and nothing else', () => {
	const f = {
		...emptyForm(),
		type: 'metric' as const,
		name: 'my gpu',
		labels: 'gpu=0',
		retries: 4
	};
	const got = metricPresets.map((p) => {
		const filled = applyPreset(f, p.id);
		const { url, metric, op, threshold, aggregate } = filled;
		assert.deepEqual(filled, { ...f, url, metric, op, threshold, aggregate });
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

void test('a preset keeps a typed URL and replaces that of another preset', () => {
	const first = applyPreset(emptyForm(), 'nvidia-temperature');
	const second = applyPreset(first, 'dcgm-free-vram');
	assert.equal(second.url, 'http://dcgm-exporter:9400/metrics');

	const typed = { ...first, url: 'http://gpu:1234/metrics' };
	const kept = applyPreset(typed, 'dcgm-free-vram');
	assert.equal(kept.url, typed.url);
	assert.equal(kept.metric, 'DCGM_FI_DEV_FB_FREE_BYTES');
});

void test('no preset leaves the form as it is', () => {
	const f = emptyForm();
	assert.equal(applyPreset(f, ''), f);
});
