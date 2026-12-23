import { api } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import { t } from '#lib/strings.js';

type Status = components['schemas']['MonitorStatus'];
export type Cause = { message: string | null; time: string };

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

// "12 นาที", "5 ชม.", "3 วัน": how long ago `from` was.
export function spanText(from: string | number, now = Date.now()): string {
	const ms = Math.max(0, now - (typeof from === 'number' ? from : Date.parse(from)));
	if (ms < HOUR) return t.span.minutes(Math.max(1, Math.floor(ms / MINUTE)));
	if (ms < 48 * HOUR) return t.span.hours(Math.floor(ms / HOUR));
	return t.span.days(Math.floor(ms / (24 * HOUR)));
}

// Why and since when a monitor has been in its state: its latest status change.
// The monitor list has no message, so each troubled monitor costs one small request.
export class Causes {
	byId = $state<Record<number, Cause>>({});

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
					if (!stale && last?.status === m.status) this.byId[m.id] = last;
				})
				.catch(() => {});
		}
		return () => {
			stale = true;
		};
	}
}
