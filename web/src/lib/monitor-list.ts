import type { components } from '#lib/api/schema.js';

type Summary = components['schemas']['MonitorSummary'];

// No channel, or every channel fails. A paused monitor sends no alerts by choice.
export function alertsNobody(m: Pick<Summary, 'status' | 'alerts'>): boolean {
	return m.alerts !== 'ok' && m.status !== 'paused';
}

// The monitors page's filters. notAlerting keeps the monitors whose alerts reach nobody.
export function filterMonitors<
	T extends Pick<Summary, 'name' | 'target' | 'status' | 'tags' | 'alerts'>
>(
	items: T[],
	f: { q: string; status: Summary['status'] | null; tag: string | null; notAlerting: boolean }
): T[] {
	const q = f.q.trim().toLowerCase();
	return items.filter(
		(m) =>
			(!f.status || m.status === f.status) &&
			(!f.tag || m.tags.includes(f.tag)) &&
			(!f.notAlerting || alertsNobody(m)) &&
			(!q || m.name.toLowerCase().includes(q) || m.target.toLowerCase().includes(q))
	);
}

// The rows a bulk action applies to: ticked, and shown now. A row that a live update takes out
// of the filter is left out until it is shown again.
export function pickedMonitors<T extends Pick<Summary, 'id'>>(shown: T[], ticked: number[]): T[] {
	return shown.filter((m) => ticked.includes(m.id));
}

type Failure = components['schemas']['BulkFailure'];

// Names of the monitors a bulk action failed on, together per reason.
export function failuresByReason(
	failed: Failure[],
	targets: { id: number; name: string }[]
): { reason: Failure['reason']; names: string[] }[] {
	return [...new Set(failed.map((f) => f.reason))].map((reason) => ({
		reason,
		names: targets
			.filter((m) => failed.some((f) => f.id === m.id && f.reason === reason))
			.map((m) => m.name)
	}));
}

// After a filter change: what it hides is unticked, so it does not come back ticked later.
export function tickedAfterFilter(shown: Pick<Summary, 'id'>[], ticked: number[]): number[] {
	return pickedMonitors(shown, ticked).map((m) => m.id);
}

// After an action: its monitors are unticked, except those worth another try. A row ticked
// while it ran stays ticked.
export function tickedAfterAction(ticked: number[], acted: number[], retry: number[]): number[] {
	return ticked.filter((id) => !acted.includes(id) || retry.includes(id));
}

// What to type before a bulk delete: the name of a single monitor, as in its own delete
// dialog, or how many there are.
export function deleteConfirmation(targets: { name: string }[]): string {
	return targets.length === 1 ? targets[0].name : String(targets.length);
}

// Why a bulk request as a whole did not work. no_answer: the server may have done it all the
// same. refused: nothing was changed.
export type BulkProblem = { kind: 'no_answer' | 'channel_gone' | 'refused'; detail?: string };

// status is undefined when no response arrived. No problem to name (a 500, an expired login):
// undefined.
export function bulkProblem(
	status: number | undefined,
	body?: components['schemas']['Problem']
): BulkProblem | undefined {
	// 502 to 504 come from a proxy that gave up on the server.
	if (!status || (status >= 502 && status <= 504)) return { kind: 'no_answer' };
	if (status !== 422) return undefined;
	const errors = body?.errors ?? [];
	if (errors.some((e) => e.field.startsWith('notificationIds.'))) return { kind: 'channel_gone' };
	return { kind: 'refused', detail: errors.map((e) => `${e.field}: ${e.message}`).join(', ') };
}
