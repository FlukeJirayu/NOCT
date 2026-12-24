import type { components } from '#lib/api/schema.js';

type Summary = components['schemas']['MonitorSummary'];

const DAY = 24 * 60 * 60 * 1000;
const SOON = 21; // days left at the first alert, see CertThresholds in internal/stats/cert.go

// Whole days left, counted as the alerts do. Negative once it has expired.
export const certDaysLeft = (expiresAt: string, now: number): number =>
	Math.floor((Date.parse(expiresAt) - now) / DAY);

// The certificates that expire soon or have expired, the soonest first. Not those of paused
// monitors: nothing checks them, so the date can be of a certificate that was replaced since.
export function expiringCerts<T extends Pick<Summary, 'status' | 'certExpiresAt'>>(
	items: T[],
	now: number
): { m: T; days: number; expiresAt: string }[] {
	return items
		.flatMap((m) => {
			if (!m.certExpiresAt || m.status === 'paused') return [];
			const days = certDaysLeft(m.certExpiresAt, now);
			return days <= SOON ? { m, days, expiresAt: m.certExpiresAt } : [];
		})
		.sort((a, b) => Date.parse(a.expiresAt) - Date.parse(b.expiresAt));
}
