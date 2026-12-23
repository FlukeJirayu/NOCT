import { api } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { t } from '#lib/strings.js';

type Status = components['schemas']['MonitorStatus'];
export type Cause = { message: string | null; time: string };

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

// "12 min", "5 h", "3 days": how long ago `from` was.
export function spanText(from: string | number, now = Date.now()): string {
	const ms = Math.max(0, now - (typeof from === 'number' ? from : Date.parse(from)));
	if (ms < HOUR) return t.span.minutes(Math.max(1, Math.floor(ms / MINUTE)));
	if (ms < 48 * HOUR) return t.span.hours(Math.floor(ms / HOUR));
	return t.span.days(Math.floor(ms / (24 * HOUR)));
}

// What the server says when a docker monitor's only container does not exist. A group
// monitor's message names the missing one instead, so it never equals this.
export const CONTAINER_GONE = 'container not found';

// A check message as shown to people; other messages stay as the server sends them.
export const causeText = (message: string) =>
	message === CONTAINER_GONE ? t.monitor.gone : message;

// Why and since when a monitor has been in its state: its latest status change.
// The monitor list has no message, so each troubled monitor costs one small request.
export class Causes {
	#found = $state<Record<number, Cause & { status: Status }>>({});

	// The cause of the state m is in now. An outage that already ended does not explain a
	// new pending state, which has no status change of its own yet.
	of(m: { id: number; status: Status }): Cause | undefined {
		const c = this.#found[m.id];
		return c?.status === m.status ? c : undefined;
	}

	// Call from an $effect with the monitors to explain; returns the effect's cleanup.
	load(list: { id: number; status: Status }[]) {
		let stale = false;
		for (const m of list) {
			void api
				.GET('/monitors/{monitorId}/changes', {
					params: { path: { monitorId: m.id }, query: { limit: 1 } }
				})
				.then(({ data }) => {
					const last = data?.items[0];
					if (stale) return;
					if (last?.status === m.status) this.#found[m.id] = last;
					else delete this.#found[m.id];
				})
				.catch(() => {});
		}
		return () => {
			stale = true;
		};
	}
}
