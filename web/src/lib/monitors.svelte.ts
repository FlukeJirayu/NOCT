import { invalidateAll } from '$app/navigation';
import { api, apiBase } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { bulkProblem, type BulkProblem } from '#lib/monitor-list.js';

type Summary = components['schemas']['MonitorSummary'];
type Heartbeat = components['schemas']['HeartbeatEvent'];
type Updated = components['schemas']['MonitorUpdatedEvent'];
type Deleted = components['schemas']['MonitorDeletedEvent'];

const RECENT = 90; // MonitorSummary.recent maxItems
const RETRY_MS = 5000;
// uptime24h only changes on monitor.updated; refetch now and then so it does not go stale.
const REFRESH_MS = 60_000;

// Live dashboard list: one fetch, then SSE patches rows in place.
// The server does not replay missed events, so every (re)connect refetches.
class MonitorStore {
	items = $state<Summary[]>([]);
	loaded = $state(false);
	connected = $state(false);
	failed = $state(false); // the last fetch, or the stream, failed

	#source: EventSource | null = null;
	#retry: ReturnType<typeof setTimeout> | undefined;
	#users = 0;
	#refresh: ReturnType<typeof setInterval> | undefined;

	#fetching = false;
	#dirty = false; // an event arrived during a refetch; the snapshot may predate it

	// Single-flight. Events that arrive meanwhile are not applied (the snapshot would
	// overwrite them); one more refetch picks them up instead.
	async refetch() {
		if (this.#fetching) {
			this.#dirty = true;
			return;
		}
		this.#fetching = true;
		try {
			do {
				this.#dirty = false;
				const { data } = await api.GET('/monitors').catch(() => ({ data: undefined }));
				this.failed = !data;
				if (data) {
					this.items = data.items;
					this.loaded = true;
				}
			} while (this.#dirty);
		} finally {
			this.#fetching = false;
		}
	}

	#apply(fn: () => void) {
		if (this.#fetching) this.#dirty = true;
		else fn();
	}

	// Start streaming; returns a stop function. Shared by every component that uses it.
	use(): () => void {
		if (this.#users++ === 0) this.#start();
		return () => {
			if (--this.#users === 0) this.#disconnect();
		};
	}

	// A page kept in the back/forward cache must not hold its stream: a browser allows only
	// about six connections per server.
	pagehide() {
		this.#disconnect();
	}
	pageshow(e: PageTransitionEvent) {
		if (e.persisted && this.#users > 0) this.#start();
	}

	#start() {
		this.#connect();
		this.#refresh = setInterval(() => void this.refetch(), REFRESH_MS);
	}

	#connect() {
		const es = new EventSource(`${apiBase}/events`);
		this.#source = es;
		es.onopen = () => {
			this.connected = true;
			void this.refetch();
		};
		es.onerror = () => {
			this.connected = false;
			this.failed = true;
			// The browser retries by itself unless the response was not 200 (e.g. 401 after
			// the session expired); then it gives up, so try again later.
			if (es.readyState === EventSource.CLOSED && this.#source === es) {
				// If the session expired, re-run the layout guard, which sends the user to /login.
				// Only then: with the server down the guard would replace the page with an error.
				void api.GET('/auth/me').then(
					({ response }) => {
						if (response.status === 401) void invalidateAll();
					},
					() => {}
				);
				this.#retry = setTimeout(() => this.#connect(), RETRY_MS);
			}
		};
		const on = <T>(name: string, fn: (data: T) => void) =>
			es.addEventListener(name, (e) => this.#apply(() => fn(JSON.parse(e.data as string) as T)));
		on<Heartbeat>('heartbeat', (b) => this.#heartbeat(b));
		on<Updated>('monitor.updated', (u) => this.#upsert(u.monitor));
		on<Deleted>('monitor.deleted', ({ monitorId }) => {
			this.items = this.items.filter((m) => m.id !== monitorId);
		});
	}

	#disconnect() {
		clearTimeout(this.#retry);
		clearInterval(this.#refresh);
		this.#source?.close();
		this.#source = null;
		this.connected = false;
	}

	#heartbeat(b: Heartbeat) {
		const m = this.items.find((x) => x.id === b.monitorId);
		// Skip beats the last snapshot already holds (same ms time as the server stores).
		if (!m || (m.lastCheckedAt && Date.parse(b.time) <= Date.parse(m.lastCheckedAt))) return;
		m.status = b.status;
		m.lastCheckedAt = b.time;
		m.lastResponseMs = b.responseMs;
		m.recent = [...m.recent, { status: b.status, time: b.time }].slice(-RECENT);
	}

	#upsert(s: Summary) {
		const i = this.items.findIndex((x) => x.id === s.id);
		if (i === -1) this.items = [...this.items, s].sort((a, b) => a.id - b.id);
		else this.items[i] = s;
	}
}

export const monitors = new MonitorStore();
addEventListener('pagehide', () => monitors.pagehide());
addEventListener('pageshow', (e) => monitors.pageshow(e));

const BULK_MAX = 500; // BulkInput.ids maxItems

// One action on many monitors. problem: the request for the ids in unsure did not work as a
// whole, and later ones were not sent. Any other failed request is an error of each monitor.
export async function bulk(
	action: components['schemas']['BulkInput']['action'],
	ids: number[],
	notificationIds?: number[]
): Promise<components['schemas']['BulkResult'] & { problem?: BulkProblem; unsure: number[] }> {
	const all: Awaited<ReturnType<typeof bulk>> = { done: [], failed: [], unsure: [] };
	for (let i = 0; i < ids.length; i += BULK_MAX) {
		const part = ids.slice(i, i + BULK_MAX);
		const { data, error, response } = await api
			.POST('/monitors/bulk', { body: { action, ids: part, notificationIds } })
			.catch(() => ({ data: undefined, error: undefined, response: undefined }));
		if (!data) {
			all.problem = bulkProblem(response?.status, error);
			if (all.problem) {
				all.unsure = ids.slice(i);
				break;
			}
		}
		all.done.push(...(data?.done ?? []));
		all.failed.push(...(data?.failed ?? part.map((id) => ({ id, reason: 'error' as const }))));
	}
	void monitors.refetch(); // the server drops a stream that falls behind in a burst of events
	return all;
}

// Both return whether the server did it.
export async function setPaused(monitorId: number, paused: boolean): Promise<boolean> {
	const path = paused ? '/monitors/{monitorId}/pause' : '/monitors/{monitorId}/resume';
	return api.POST(path, { params: { path: { monitorId } } }).then(
		({ response }) => response.ok,
		() => false
	);
}

export async function deleteMonitor(monitorId: number): Promise<boolean> {
	return api.DELETE('/monitors/{monitorId}', { params: { path: { monitorId } } }).then(
		({ response }) => response.ok || response.status === 404, // already gone
		() => false
	);
}
