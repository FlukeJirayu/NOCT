// What the header says about all monitors. It never says "up" unless the data is current.

export const OFFLINE_MS = 30_000; // without live data for this long: disconnected
// The server sends a ping every 25 seconds, so a stream this silent is dead, even if it still
// looks open.
export const SILENT_MS = 60_000;

export type Counts = {
	total: number;
	active: number; // neither paused nor in maintenance
	down: number;
	warning: number;
	unknown: number; // Docker gave no answer
	maintenance: number; // the last check failed, during maintenance
	filter: string | null; // the one status to list; null = no single one
};

const calm = ['up', 'paused', 'maintenance'];

// Any status this page does not know is a warning: it needs a look, and is not up.
export function countStatuses(statuses: string[]): Counts {
	const down = statuses.filter((s) => s === 'down').length;
	const unsure = statuses.filter((s) => s !== 'down' && !calm.includes(s));
	const unknown = unsure.filter((s) => s === 'unknown').length;
	const maintenance = statuses.filter((s) => s === 'maintenance').length;
	return {
		total: statuses.length,
		active: statuses.filter((s) => s !== 'paused' && s !== 'maintenance').length,
		down,
		warning: unsure.length - unknown,
		unknown,
		maintenance,
		filter: down
			? 'down'
			: unsure.length
				? new Set(unsure).size === 1
					? unsure[0]
					: null
				: maintenance
					? 'maintenance'
					: null
	};
}

// The counts to name, worst first.
export function problemsOf(counts: Counts) {
	return (['down', 'warning', 'unknown'] as const).filter((k) => counts[k]);
}

export type LiveKind =
	| 'connecting'
	| 'reconnecting'
	| 'disconnected'
	| 'paused' // no stream for this tab; the list is fetched each minute
	| 'unhealthy' // the server answers, but does not record checks
	| 'none'
	| 'down'
	| 'warning'
	| 'unknown'
	| 'maintenance' // no problem, but not everything is up
	| 'idle'
	| 'up';

export function liveKind(s: {
	live: boolean; // the stream is open and the list was fetched since it opened
	paused: boolean;
	failed: boolean; // the last fetch
	first: boolean; // no data yet
	healthy: boolean; // what /healthz said at the last fetch
	lostMs: number; // time since live was last true, or since the stream was started
	silentMs: number; // time since the stream last sent anything
	counts: Counts;
}): LiveKind {
	// Paused, but the fetches fail too: that is a server that does not answer.
	if (s.paused && !s.failed) return s.healthy ? 'paused' : 'unhealthy';
	if (!s.live && s.lostMs >= OFFLINE_MS) return 'disconnected';
	if (!s.live || s.silentMs >= SILENT_MS) return s.first ? 'connecting' : 'reconnecting';
	if (!s.healthy) return 'unhealthy';
	const { total, active, maintenance } = s.counts;
	if (!total) return 'none';
	const [worst] = problemsOf(s.counts);
	if (worst) return worst;
	if (maintenance) return 'maintenance';
	return active ? 'up' : 'idle';
}
