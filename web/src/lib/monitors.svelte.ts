import { untrack } from 'svelte';
import { api, apiBase } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { countStatuses, liveKind, SILENT_MS } from '#lib/live-status.js';
import { bulkProblem, shownStatus, type BulkProblem } from '#lib/monitor-list.js';
import { t } from '#lib/strings.js';

type Summary = components['schemas']['MonitorSummary'];
type Heartbeat = components['schemas']['HeartbeatEvent'];
type Updated = components['schemas']['MonitorUpdatedEvent'];
type Deleted = components['schemas']['MonitorDeletedEvent'];

const RECENT = 90; // MonitorSummary.recent maxItems
const RETRY_MS = 5000;
// uptime24h only changes on monitor.updated; refetch now and then so it does not go stale.
const REFRESH_MS = 60_000;
const TIMEOUT_MS = 20_000; // a refetch that hangs must not block the next ones
// A browser allows about six connections per server, for all tabs together. So a hidden tab
// gives up its stream after this time, or at once when another tab needs one.
const HIDDEN_MS = 30_000;
// Visible tabs that stream at the same time. The others fetch the list each minute, which
// leaves connections for requests and for a log.
const MAX_STREAMS = 4;
const WAIT_MS = 5000; // a stream that has not opened by now has no free connection

// Between tabs. Without to: who has a stream? With it: I have one.
type Message = { from: number; to?: number };

// Live dashboard list: one fetch, then SSE patches rows in place.
// The server does not replay missed events, so every (re)connect refetches.
class MonitorStore {
	items = $state<Summary[]>([]);
	loaded = $state(false);
	updatedAt = $state<number | null>(null); // the last event or fetch
	live = $state(false); // the stream is open and the list was fetched since it opened
	#lostAt = $state(0); // when live ended, or the stream was started
	#now = $state(0);
	#heardAt = $state(0); // when the stream last sent anything, or was opened
	#paused = $state(false); // no stream: see MAX_STREAMS and WAIT_MS
	#healthy = $state(true);
	failed = $state(false); // the last fetch, or the stream, failed

	counts = $derived(countStatuses(this.items.map(shownStatus)));
	// Also those that pass their checks.
	inMaintenance = $derived(this.items.filter((m) => m.maintenance?.active).length);
	kind = $derived(
		liveKind({
			live: this.live,
			paused: this.#paused,
			failed: this.failed,
			first: this.updatedAt === null,
			healthy: this.#healthy,
			lostMs: this.#now - this.#lostAt,
			silentMs: this.#now - this.#heardAt,
			counts: this.counts
		})
	);
	// The statuses are the last known ones, not the current ones.
	old = $derived(
		['connecting', 'reconnecting', 'disconnected', 'paused', 'unhealthy'].includes(this.kind)
	);

	text = $derived.by(() => {
		const { down, warning, maintenance } = this.counts;
		if (this.kind === 'maintenance')
			return t.live.maintenance(Math.max(maintenance, this.inMaintenance));
		if (this.kind === 'warning') return t.live.warning(warning);
		if (this.kind !== 'down') return t.live[this.kind];
		return warning ? `${t.live.down(down)}, ${t.live.warning(warning)}` : t.live.down(down);
	});

	#source: EventSource | null = null;
	#opened: object | null = null; // a new object each time the stream opens
	#waiting = false; // the first stream since the start has neither opened nor failed
	#tabs: BroadcastChannel | null = null; // open only while started
	#id = Math.random(); // of this tab
	#streams = 0; // in other visible tabs
	#hidden: ReturnType<typeof setTimeout> | undefined;
	#clock: ReturnType<typeof setInterval> | undefined;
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
				const opened = this.#opened;
				const signal = AbortSignal.timeout(TIMEOUT_MS);
				const [data, health] = await Promise.all([
					api.GET('/monitors', { signal }).then(
						(r) => r.data,
						() => undefined
					),
					// The list also loads while Noct cannot record checks, say on a full disk.
					api.GET('/healthz', { signal }).then(
						(r) => r.response,
						() => undefined
					)
				]);
				this.failed = !data || !health;
				if (health) this.#healthy = health.ok;
				if (data) {
					this.items = data.items;
					this.loaded = true;
					this.updatedAt = Date.now();
				}
				if (data && health) {
					if (opened && opened === this.#opened) {
						this.live = true;
						this.#paused = false;
					}
				} else if (this.#opened || this.#paused) {
					this.#lost();
					clearTimeout(this.#retry);
					this.#retry = setTimeout(() => void this.refetch(), RETRY_MS);
				}
			} while (this.#dirty);
		} finally {
			this.#fetching = false;
		}
	}

	#heard() {
		this.#heardAt = this.updatedAt = Date.now();
	}

	#apply(fn: () => void) {
		this.#heard();
		if (this.#fetching) this.#dirty = true;
		else fn();
	}

	// Start streaming; returns a stop function. Shared by every component that uses it.
	use(): () => void {
		this.#users++;
		untrack(() => this.#start()); // the caller's effect must not run again when the state changes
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
		if (e.persisted) this.#start();
	}
	visibilitychange() {
		clearTimeout(this.#hidden);
		if (document.hidden) this.#hidden = setTimeout(() => this.#disconnect(), HIDDEN_MS);
		else this.#start();
	}

	// Does nothing if already started, or not needed now: a tab opened in the background
	// starts when it is first shown.
	#start() {
		if (this.#clock || !this.#users || document.hidden) return;
		// Not named after the base path: the connection limit is per host, so another Noct under
		// another path shares it.
		if (typeof BroadcastChannel !== 'undefined') {
			this.#tabs = new BroadcastChannel('noct-stream');
			this.#tabs.onmessage = (e) => this.#message(e.data as Message);
		}
		this.#lostAt = this.#now = Date.now();
		this.#waiting = true;
		this.#clock = setInterval(() => this.#tick(), 1000);
		this.#join();
		this.#refresh = setInterval(() => {
			if (this.#paused) this.#join();
			else void this.refetch();
		}, REFRESH_MS);
	}

	// Opens the stream and asks the other tabs whether they have one.
	#join() {
		this.#streams = 0;
		this.#connect();
		this.#tabs?.postMessage({ from: this.#id } satisfies Message);
		if (this.#paused) void this.refetch();
	}

	#message(m: Message) {
		if (m.to === undefined) {
			if (document.hidden) this.#disconnect();
			else if (this.#source && !this.#paused)
				this.#tabs?.postMessage({ from: this.#id, to: m.from } satisfies Message);
		} else if (m.to === this.#id && ++this.#streams === MAX_STREAMS) this.#pause();
	}

	#pause() {
		this.#source?.close();
		this.#source = null;
		this.#opened = null;
		this.#lost();
		this.#poll();
	}

	#poll() {
		this.#waiting = false;
		if (this.#paused) return; // #join fetches
		this.#paused = true;
		void this.refetch();
	}

	#tick() {
		this.#now = Date.now();
		if (this.#waiting && this.#now - this.#lostAt >= WAIT_MS) {
			this.#poll(); // the stream may still open, once a connection is free
		} else if (this.#source && this.#now - this.#heardAt >= SILENT_MS) {
			this.#opened = null;
			this.#lost();
			this.#connect();
		}
	}

	#connect() {
		clearTimeout(this.#retry);
		this.#source?.close();
		const es = new EventSource(`${apiBase}/events`);
		this.#source = es;
		this.#heardAt = Date.now();
		es.onopen = () => {
			this.#waiting = false; // #paused ends with the fetch, so that nothing shows in between
			this.#heard();
			this.#opened = {};
			void this.refetch();
		};
		es.onerror = () => {
			this.#opened = null;
			this.#lost();
			this.#waiting = this.#paused = false;
			this.failed = true;
			// The browser retries by itself unless the response was not 200 (e.g. 401 after
			// the session expired); then it gives up, so try again later.
			if (es.readyState === EventSource.CLOSED && this.#source === es) {
				// An expired session answers 401 here too, and that sends the user to /login.
				void this.refetch();
				clearTimeout(this.#retry);
				this.#retry = setTimeout(() => this.#connect(), RETRY_MS);
			}
		};
		const on = <T>(name: string, fn: (data: T) => void) =>
			es.addEventListener(name, (e) => this.#apply(() => fn(JSON.parse(e.data as string) as T)));
		es.addEventListener('ping', () => this.#heard());
		on<Heartbeat>('heartbeat', (b) => this.#heartbeat(b));
		on<Updated>('monitor.updated', (u) => this.#upsert(u.monitor));
		on<Deleted>('monitor.deleted', ({ monitorId }) => {
			this.items = this.items.filter((m) => m.id !== monitorId);
		});
	}

	#lost() {
		if (this.live || (this.#paused && !this.failed)) this.#lostAt = this.#now = Date.now();
		this.live = false;
	}

	#disconnect() {
		clearTimeout(this.#hidden);
		clearInterval(this.#clock);
		this.#clock = undefined;
		this.#waiting = this.#paused = false;
		this.#opened = null;
		this.#tabs?.close();
		this.#tabs = null;
		clearTimeout(this.#retry);
		clearInterval(this.#refresh);
		this.#source?.close();
		this.#source = null;
		this.#lost();
	}

	#heartbeat(b: Heartbeat) {
		const m = this.items.find((x) => x.id === b.monitorId);
		// Skip beats the last snapshot already holds (same ms time as the server stores).
		if (!m || (m.lastCheckedAt && Date.parse(b.time) <= Date.parse(m.lastCheckedAt))) return;
		// A check that could not reach Docker says nothing about the monitor, which keeps its status.
		if (b.status !== 'unknown') m.status = b.status;
		m.lastCheckedAt = b.time;
		m.lastResponseMs = b.responseMs;
		m.recent = [...m.recent, { status: b.status, time: b.time }].slice(-RECENT);
	}

	// Shows a pin before the server has answered. Returns the ids that changed, to take it back.
	markPinned(ids: number[], pinned: boolean): number[] {
		const changed = this.items.filter((m) => m.pinned !== pinned && ids.includes(m.id));
		for (const m of changed) m.pinned = pinned;
		return changed.map((m) => m.id);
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
document.addEventListener('visibilitychange', () => monitors.visibilitychange());

const BULK_MAX = 500; // BulkInput.ids maxItems

// One action on many monitors. problem: the request for the ids in unsure did not work as a
// whole, and later ones were not sent. Any other failed request is an error of each monitor.
export async function bulk(
	action: components['schemas']['BulkInput']['action'],
	ids: number[],
	notificationIds?: number[]
): Promise<components['schemas']['BulkResult'] & { problem?: BulkProblem; unsure: number[] }> {
	const all: Awaited<ReturnType<typeof bulk>> = { done: [], failed: [], unsure: [] };
	const pin = action === 'pin' || action === 'unpin';
	const marked = pin ? monitors.markPinned(ids, action === 'pin') : [];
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
	const undo = marked.filter((id) => !all.done.includes(id));
	if (undo.length) monitors.markPinned(undo, action !== 'pin');
	void monitors.refetch(); // the server drops a stream that falls behind in a burst of events
	return all;
}

// These return whether the server did it.
export async function setPaused(monitorId: number, paused: boolean): Promise<boolean> {
	const path = paused ? '/monitors/{monitorId}/pause' : '/monitors/{monitorId}/resume';
	return api.POST(path, { params: { path: { monitorId } } }).then(
		({ response }) => response.ok,
		() => false
	);
}

export async function setPinned(monitorId: number, pinned: boolean): Promise<boolean> {
	const marked = monitors.markPinned([monitorId], pinned);
	const params = { params: { path: { monitorId } } };
	const path = '/monitors/{monitorId}/pin';
	const ok = await (pinned ? api.PUT(path, params) : api.DELETE(path, params)).then(
		({ response }) => response.ok,
		() => false
	);
	if (!ok) monitors.markPinned(marked, !pinned);
	void monitors.refetch(); // one that was under way may have put the old value back
	return ok;
}

export async function startMaintenance(
	monitorIds: number[],
	minutes: number
): Promise<{ error?: string }> {
	const { error } = await api
		.POST('/maintenance/start', {
			body: { monitorIds, minutes, name: t.maintenance.start.name, note: '' }
		})
		.catch(() => ({ error: { title: t.errors.network, detail: undefined, errors: undefined } }));
	void monitors.refetch();
	return { error: error && (error.errors?.[0]?.message ?? error.detail ?? error.title) };
}

export async function endMaintenance(windowId: number): Promise<boolean> {
	const ok = await api.POST('/maintenance/{windowId}/end', { params: { path: { windowId } } }).then(
		({ response }) => response.ok || response.status === 404, // deleted, so it has ended
		() => false
	);
	void monitors.refetch();
	return ok;
}

export async function deleteMonitor(monitorId: number): Promise<boolean> {
	return api.DELETE('/monitors/{monitorId}', { params: { path: { monitorId } } }).then(
		({ response }) => response.ok || response.status === 404, // already gone
		() => false
	);
}
