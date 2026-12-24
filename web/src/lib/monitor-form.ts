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
	threshold: number | null; // memory, metric
	unit: 'percent' | 'mb';
	metric: string;
	labels: string; // "name=value" per line
	aggregate: MetricConfig['aggregate'];
	op: MetricConfig['op'];
	method: Method;
	body: string;
	headers: string; // "Name: value" per line
	acceptedStatusCodes: string; // comma separated
	maxRedirects: number;
	keyword: string;
	invertKeyword: boolean;
	ignoreTls: boolean;
	certExpiryAlert: boolean;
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
	method: 'GET',
	body: '',
	headers: '',
	acceptedStatusCodes: '200-299',
	maxRedirects: 10,
	keyword: '',
	invertKeyword: false,
	ignoreTls: false,
	certExpiryAlert: true,
	intervalSeconds: 60,
	retryIntervalSeconds: null,
	timeoutSeconds: 10,
	retries: 1,
	resendEveryChecks: 0,
	upsideDown: false,
	tags: '',
	notificationIds: []
});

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
			certExpiryAlert: h.certExpiryAlert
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
					certExpiryAlert: f.certExpiryAlert
				}
			};
		}
	}
}

const types = ['http', 'tcp', 'ping', 'dns', 'push', 'docker', 'memory', 'metric'];

// Maps a 422 field such as "tcp.host" or "http.acceptedStatusCodes.0" to a form field.
export function formField(apiField: string): keyof FormState | 'form' {
	const parts = apiField.split('.');
	const key = (types.includes(parts[0]) ? (parts[1] ?? 'form') : parts[0]) as keyof FormState;
	return key in emptyForm() ? key : 'form';
}
