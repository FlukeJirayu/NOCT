import type { components } from '#lib/api/schema.js';

type Monitor = components['schemas']['Monitor'];
export type MonitorInput = components['schemas']['MonitorInput'];
type Method = components['schemas']['HttpConfig']['method'];
export type MonitorType = MonitorInput['type'];
type MetricConfig = components['schemas']['MetricConfig'];
type RecordType = components['schemas']['DnsConfig']['recordType'];

// Flat, string-friendly state for the monitor form. Defaults mirror api/openapi.yaml.
export type FormState = {
	name: string;
	type: MonitorType;
	url: string; // http, metric
	host: string; // tcp, ping, dns
	port: number | null;
	packets: number;
	recordType: RecordType;
	resolver: string;
	expectedValue: string;
	containers: string[]; // docker, memory
	memoryOf: 'host' | 'containers';
	threshold: number | null; // memory, metric, disk
	unit: 'percent' | 'mb';
	metric: string;
	labels: string; // "name=value" per line
	aggregate: MetricConfig['aggregate'];
	op: MetricConfig['op'];
	path: string; // disk
	method: Method;
	body: string;
	headers: string; // "Name: value" per line
	acceptedStatusCodes: string; // comma separated
	maxRedirects: number;
	keyword: string;
	invertKeyword: boolean;
	ignoreTls: boolean;
	certExpiryAlert: boolean;
	domainExpiryAlert: boolean;
	intervalSeconds: number;
	retryIntervalSeconds: number | null;
	timeoutSeconds: number;
	retries: number;
	resendEveryChecks: number;
	upsideDown: boolean;
	tags: string;
	notificationIds: number[];
};

export const emptyForm = (): FormState => ({
	name: '',
	type: 'http',
	url: 'https://',
	host: '',
	port: null,
	packets: 3,
	recordType: 'A',
	resolver: '',
	expectedValue: '',
	containers: [],
	memoryOf: 'host',
	threshold: 90,
	unit: 'percent',
	metric: '',
	labels: '',
	aggregate: 'max',
	op: 'gt',
	path: '/',
	method: 'GET',
	body: '',
	headers: '',
	acceptedStatusCodes: '200-299',
	maxRedirects: 10,
	keyword: '',
	invertKeyword: false,
	ignoreTls: false,
	certExpiryAlert: true,
	domainExpiryAlert: true,
	intervalSeconds: 60,
	retryIntervalSeconds: null,
	timeoutSeconds: 10,
	retries: 1,
	resendEveryChecks: 0,
	upsideDown: false,
	tags: '',
	notificationIds: []
});

// Memory and disk start at 90%. No threshold suits every metric, so that one starts empty.
export const withType = (f: FormState, type: MonitorType): FormState => ({
	...f,
	type,
	threshold: type === 'metric' ? null : 90
});

const nvidia = 'http://nvidia-gpu-exporter:9835/metrics';
const dcgm = 'http://dcgm-exporter:9400/metrics';
const GiB = 1024 ** 3;

// Starting points for GPU exporters. dcgm-exporter 4.9 renamed its metrics and changed
// utilisation from percent to 0-1 and memory from MiB to bytes.
// prettier-ignore
export const metricPresets = [
	{ id: 'nvidia-temperature', exporter: 'nvidia_gpu_exporter', kind: 'temperature', url: nvidia, metric: 'nvidia_smi_temperature_gpu', op: 'gt', threshold: 85, aggregate: 'max' },
	{ id: 'nvidia-free-vram', exporter: 'nvidia_gpu_exporter', kind: 'freeVram', url: nvidia, metric: 'nvidia_smi_memory_free_bytes', op: 'lt', threshold: GiB, aggregate: 'min' },
	{ id: 'nvidia-utilisation', exporter: 'nvidia_gpu_exporter', kind: 'utilisation', url: nvidia, metric: 'nvidia_smi_utilization_gpu_ratio', op: 'gt', threshold: 0.95, aggregate: 'max' },
	{ id: 'dcgm-temperature', exporter: 'dcgm-exporter ≥ 4.9', kind: 'temperature', url: dcgm, metric: 'DCGM_FI_DEV_GPU_TEMP_CELSIUS', op: 'gt', threshold: 85, aggregate: 'max' },
	{ id: 'dcgm-free-vram', exporter: 'dcgm-exporter ≥ 4.9', kind: 'freeVram', url: dcgm, metric: 'DCGM_FI_DEV_FB_FREE_BYTES', op: 'lt', threshold: GiB, aggregate: 'min' },
	{ id: 'dcgm-utilisation', exporter: 'dcgm-exporter ≥ 4.9', kind: 'utilisation', url: dcgm, metric: 'DCGM_FI_DEV_GPU_UTIL_RATIO', op: 'gt', threshold: 0.95, aggregate: 'max' },
	{ id: 'dcgm-old-temperature', exporter: 'dcgm-exporter ≤ 4.8', kind: 'temperature', url: dcgm, metric: 'DCGM_FI_DEV_GPU_TEMP', op: 'gt', threshold: 85, aggregate: 'max' },
	{ id: 'dcgm-old-free-vram', exporter: 'dcgm-exporter ≤ 4.8', kind: 'freeVram', url: dcgm, metric: 'DCGM_FI_DEV_FB_FREE', op: 'lt', threshold: 1024, aggregate: 'min' },
	{ id: 'dcgm-old-utilisation', exporter: 'dcgm-exporter ≤ 4.8', kind: 'utilisation', url: dcgm, metric: 'DCGM_FI_DEV_GPU_UTIL', op: 'gt', threshold: 95, aggregate: 'max' }
] as const;

// Fills the metric fields from a preset. The URL changes only while it is untouched or came
// from another preset.
export function applyPreset(f: FormState, id: string): FormState {
	const p = metricPresets.find((x) => x.id === id);
	if (!p) return f;
	const { metric, op, threshold, aggregate } = p;
	const url = f.url.trim();
	return {
		...f,
		metric,
		op,
		threshold,
		aggregate,
		url: ['', 'https://', nvidia, dcgm].includes(url) ? p.url : f.url
	};
}

const list = (s: string) =>
	s
		.split(',')
		.map((x) => x.trim())
		.filter(Boolean);

export function fromMonitor(m: Monitor): FormState {
	const f = emptyForm();
	const h = m.http;
	if (h) {
		Object.assign(f, {
			url: h.url,
			method: h.method,
			body: h.body ?? '',
			headers: Object.entries(h.headers)
				.map(([k, v]) => `${k}: ${v}`)
				.join('\n'),
			acceptedStatusCodes: h.acceptedStatusCodes.join(', '),
			maxRedirects: h.maxRedirects,
			keyword: h.keyword ?? '',
			invertKeyword: h.invertKeyword,
			ignoreTls: h.ignoreTls,
			certExpiryAlert: h.certExpiryAlert,
			domainExpiryAlert: h.domainExpiryAlert ?? false
		});
	}
	if (m.tcp) Object.assign(f, { host: m.tcp.host, port: m.tcp.port });
	if (m.ping) Object.assign(f, { host: m.ping.host, packets: m.ping.packets ?? 3 });
	if (m.docker) f.containers = m.docker.containers;
	if (m.memory)
		Object.assign(f, {
			memoryOf: m.memory.containers ? 'containers' : 'host',
			containers: m.memory.containers ?? [],
			threshold: m.memory.threshold,
			unit: m.memory.unit
		});
	if (m.metric)
		Object.assign(f, {
			...m.metric,
			labels: Object.entries(m.metric.labels)
				.map(([k, v]) => `${k}=${v}`)
				.join('\n')
		});
	if (m.disk) Object.assign(f, m.disk);
	if (m.dns)
		Object.assign(f, {
			host: m.dns.host,
			recordType: m.dns.recordType,
			resolver: m.dns.resolver ?? '',
			expectedValue: m.dns.expectedValue ?? ''
		});
	return {
		...f,
		name: m.name,
		type: m.type,
		intervalSeconds: m.intervalSeconds,
		retryIntervalSeconds: m.retryIntervalSeconds,
		timeoutSeconds: m.timeoutSeconds,
		retries: m.retries,
		resendEveryChecks: m.resendEveryChecks,
		upsideDown: m.upsideDown,
		tags: m.tags.join(', '),
		notificationIds: m.notificationIds
	};
}

// Why the server refuses a disk path; null when it does not.
export function pathProblem(path: string): 'start' | 'control' | 'long' | null {
	const p = path.trim();
	if (!p.startsWith('/')) return 'start';
	if (/\p{Cc}/u.test(p)) return 'control';
	return [...p].length > 4096 ? 'long' : null;
}

// The first label line that cannot be sent as typed: no name=value, or a name used before.
// Labels are sent as an object, where a repeated name would silently replace the first.
export function labelProblem(labels: string): { kind: 'format' | 'duplicate'; at: string } | null {
	const seen = new Set<string>();
	for (const line of labels.split('\n').map((x) => x.trim())) {
		if (!line) continue;
		const i = line.indexOf('=');
		if (i < 1) return { kind: 'format', at: line };
		const name = line.slice(0, i).trim();
		if (seen.has(name)) return { kind: 'duplicate', at: name };
		seen.add(name);
	}
	return null;
}

export function toInput(f: FormState): MonitorInput {
	const base = {
		name: f.name.trim(),
		type: f.type,
		intervalSeconds: f.intervalSeconds,
		retryIntervalSeconds: f.retryIntervalSeconds || null,
		timeoutSeconds: f.timeoutSeconds,
		retries: f.retries,
		resendEveryChecks: f.resendEveryChecks,
		upsideDown: f.upsideDown,
		tags: list(f.tags),
		notificationIds: f.notificationIds
	};
	const host = f.host.trim();
	switch (f.type) {
		case 'tcp':
			return { ...base, tcp: { host, port: f.port ?? 0 } };
		case 'ping':
			return { ...base, ping: { host, packets: f.packets } };
		case 'dns':
			return {
				...base,
				dns: {
					host,
					recordType: f.recordType,
					resolver: f.resolver.trim() || null,
					expectedValue: f.expectedValue.trim() || null
				}
			};
		case 'push':
			return { ...base, push: {} };
		case 'docker':
			return { ...base, docker: { containers: f.containers } };
		case 'memory':
			return {
				...base,
				memory: {
					// An empty list is rejected by the API, so it never turns into the host.
					containers: f.memoryOf === 'host' ? null : f.containers,
					threshold: f.threshold ?? 0,
					unit: f.unit
				}
			};
		case 'disk':
			return { ...base, disk: { path: f.path.trim(), threshold: f.threshold ?? 0 } };
		case 'metric':
			return {
				...base,
				metric: {
					url: f.url.trim(),
					metric: f.metric.trim(),
					// A line without "=" is kept: dropping it would silently widen the filter.
					labels: Object.fromEntries(
						f.labels
							.split('\n')
							.filter((line) => line.trim())
							.map((line) => {
								const [name, ...value] = line.split('=');
								return [name.trim(), value.join('=').trim()];
							})
					),
					aggregate: f.aggregate,
					op: f.op,
					// An empty input is null, which the API rejects. 0 is a valid threshold.
					threshold: f.threshold as number
				}
			};
		case 'http': {
			const headers: Record<string, string> = {};
			for (const line of f.headers.split('\n')) {
				const i = line.indexOf(':');
				if (i > 0) headers[line.slice(0, i).trim()] = line.slice(i + 1).trim();
			}
			return {
				...base,
				http: {
					url: f.url.trim(),
					method: f.method,
					body: f.method === 'POST' && f.body ? f.body : null,
					headers,
					acceptedStatusCodes: list(f.acceptedStatusCodes),
					maxRedirects: f.maxRedirects,
					keyword: f.keyword || null,
					invertKeyword: f.invertKeyword,
					ignoreTls: f.ignoreTls,
					certExpiryAlert: f.certExpiryAlert,
					domainExpiryAlert: f.domainExpiryAlert
				}
			};
		}
	}
}

// The URL without "user:password@", for display. Not new URL(): it throws on some addresses
// that the server accepts, and the password must not show then either.
export const hideUserInfo = (url: string) => url.replace(/^([a-z]+:\/\/)[^/?#]*@/i, '$1');

const types = ['http', 'tcp', 'ping', 'dns', 'push', 'docker', 'memory', 'metric', 'disk'];

// Maps a 422 field such as "tcp.host" or "http.acceptedStatusCodes.0" to a form field.
export function formField(apiField: string): keyof FormState | 'form' {
	const parts = apiField.split('.');
	const key = (types.includes(parts[0]) ? (parts[1] ?? 'form') : parts[0]) as keyof FormState;
	return key in emptyForm() ? key : 'form';
}
