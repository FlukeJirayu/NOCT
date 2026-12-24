import type { components } from '#lib/api/schema.js';

type Domain = components['schemas']['DomainStatus'];
type Summary = Pick<components['schemas']['MonitorSummary'], 'id' | 'name' | 'status' | 'domain'>;

export const DOMAIN_WARN_DAYS = 30; // the first alert

// What can be said about the date. 'checking': it has passed, but the registry has not been heard
// since, and the domain may have been renewed. 'missing': the registry had the domain before.
export function domainPhase(d: Domain): 'left' | 'expired' | 'checking' | 'missing' | null {
	if (d.expiresAt === null || d.daysLeft === null) return null;
	if (d.state === 'not_found') return 'missing';
	return d.daysLeft >= 0 ? 'left' : d.expired ? 'expired' : 'checking';
}

// Full days since the date passed: daysLeft is -1 for the first 24 hours.
export const daysAgo = (daysLeft: number) => -daysLeft - 1;

// Domains that need attention, soonest first, each once with the monitors on it.
// A paused monitor is not checked, so its domain is not looked up and the date can be old.
export function expiringDomains<M extends Summary>(items: M[]) {
	const found = new Map<
		string,
		{
			name: string;
			phase: NonNullable<ReturnType<typeof domainPhase>>;
			daysLeft: number;
			expiresAt: string;
			monitors: M[];
		}
	>();
	for (const m of items) {
		const d = m.domain;
		const phase = d && domainPhase(d);
		if (m.status === 'paused' || !phase || d.expiresAt === null || d.daysLeft === null) continue;
		if (phase === 'left' && d.daysLeft > DOMAIN_WARN_DAYS) continue;
		const seen = found.get(d.name);
		if (seen) seen.monitors.push(m);
		else
			found.set(d.name, {
				name: d.name,
				phase,
				daysLeft: d.daysLeft,
				expiresAt: d.expiresAt,
				monitors: [m]
			});
	}
	return [...found.values()].sort(
		(a, b) => a.expiresAt.localeCompare(b.expiresAt) || a.name.localeCompare(b.name)
	);
}
