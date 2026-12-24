import type { components } from '#lib/api/schema.js';

type Summary = Pick<components['schemas']['MonitorSummary'], 'id' | 'name' | 'status' | 'domain'>;

export const DOMAIN_WARN_DAYS = 30; // the first alert

// Domains that expire soon or have expired, soonest first, each once with the monitors on it.
// A paused monitor is not checked, so its domain is not looked up and the date can be old.
export function expiringDomains<M extends Summary>(items: M[]) {
	const found = new Map<
		string,
		{ name: string; daysLeft: number; expiresAt: string; monitors: M[] }
	>();
	for (const m of items) {
		const d = m.domain;
		if (m.status === 'paused' || !d?.expiresAt || d.daysLeft === null) continue;
		if (d.daysLeft > DOMAIN_WARN_DAYS) continue;
		const seen = found.get(d.name);
		if (seen) seen.monitors.push(m);
		else
			found.set(d.name, {
				name: d.name,
				daysLeft: d.daysLeft,
				expiresAt: d.expiresAt,
				monitors: [m]
			});
	}
	return [...found.values()].sort(
		(a, b) => a.expiresAt.localeCompare(b.expiresAt) || a.name.localeCompare(b.name)
	);
}
