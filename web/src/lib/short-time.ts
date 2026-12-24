const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

// How long ago a time was, in its largest whole unit; strings.ts has the words (t.ago).
// A time ahead of this clock counts as now. null = not a date.
export function shortTime(time: string, now: number) {
	const ms = now - Date.parse(time);
	if (Number.isNaN(ms)) return null;
	if (ms < MINUTE) return { unit: 'now', n: 0 } as const;
	if (ms < HOUR) return { unit: 'minutes', n: Math.floor(ms / MINUTE) } as const;
	if (ms < DAY) return { unit: 'hours', n: Math.floor(ms / HOUR) } as const;
	return { unit: 'days', n: Math.floor(ms / DAY) } as const;
}
