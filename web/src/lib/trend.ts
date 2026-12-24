// Numbers behind the overview's metric cards: a day of history and the change from the
// day before. A change is null when there is not enough history to compare honestly.
const HOUR = 3_600_000;
const DAY = 24 * HOUR;

type MemoryPoint = { time: string; usedBytes: number };

// Percent of RAM in use over the last 24 hours, and the change in percentage points from
// the reading closest to 24 hours ago (within 30 minutes of it).
export function ramTrend(points: MemoryPoint[], totalBytes: number, now: number) {
	const pct = (p: MemoryPoint) => (p.usedBytes / totalBytes) * 100;
	const at = points.map((p) => ({ t: Date.parse(p.time), v: pct(p) }));
	const day = at.filter((p) => p.t > now - DAY);
	const before = at
		.filter((p) => Math.abs(p.t - (now - DAY)) <= HOUR / 2)
		.sort((a, b) => Math.abs(a.t - (now - DAY)) - Math.abs(b.t - (now - DAY)))[0];
	const last = day.at(-1);
	return {
		values: day.map((p) => p.v),
		delta: before && last ? Math.round(last.v - before.v) : null
	};
}

// Outages per hour over the last 24 hours (oldest first) and the change in their number
// from the 24 hours before. times are the starts of outages in the last 48 hours.
// complete is false when the list hit the API's page limit. watchingSince is the oldest
// record Noct has from the last 48 hours; without one about that old, Noct was not
// running at the start of the day before and there is nothing fair to compare with. It
// does not prove Noct ran without a break since then.
export function outageTrend(
	times: number[],
	now: number,
	complete: boolean,
	watchingSince: number
) {
	const hours = Array.from({ length: 24 }, () => 0);
	let before = 0;
	for (const t of times) {
		// The server's clock can run ahead of this one: such an outage belongs to the newest hour.
		const ago = Math.max(0, Math.floor((now - t) / HOUR));
		if (ago < 24) hours[23 - ago]++;
		else if (ago >= 24 && ago < 48) before++;
	}
	const count = hours.reduce((a, b) => a + b, 0);
	const comparable = complete && watchingSince <= now - 2 * DAY + HOUR;
	return { hours, count, delta: comparable ? count - before : null };
}

// How to read a change: a lower response time is better, a higher uptime is better.
export function verdict(change: number, better: 'lower' | 'higher') {
	if (change === 0) return 'same';
	return change < 0 === (better === 'lower') ? 'better' : 'worse';
}

// The values that exist and their range, or null when there are too few to draw a line.
export function sparkRange(values: (number | null)[]) {
	const known = values.filter((v) => v !== null);
	return known.length < 2 ? null : { min: Math.min(...known), max: Math.max(...known) };
}

type Range = { min: number; max: number };

// The scale of an uptime line: 100 at the top and at least 5 points tall, so that a dip to
// 99.99 looks as small as it is.
export function uptimeScale(range: Range): Range {
	return { min: Math.min(95, range.min), max: 100 };
}

// The scale of a response time line: at least 20% of the highest value and 5 ms tall, with
// the line in the middle, so that noise does not look like a spike.
export function responseScale({ min, max }: Range): Range {
	const span = Math.max(max - min, max * 0.2, 5);
	const low = Math.max(0, (min + max - span) / 2);
	return { min: low, max: low + span };
}

// An SVG path through values, in a box of the given size. Low values sit at the bottom.
// scale sets the values at the bottom and the top; by default the line fills the box.
// null leaves a gap; a value with a gap on both sides becomes a dot.
export function sparkPath(
	values: (number | null)[],
	width: number,
	height: number,
	scale: Range | null = sparkRange(values)
) {
	if (!scale) return '';
	const span = scale.max - scale.min;
	const step = width / (values.length - 1);
	const known = (i: number) => (values[i] ?? null) !== null;
	return values
		.flatMap((v, i) => {
			if (v === null) return [];
			const y = span ? height - ((v - scale.min) / span) * height : height / 2;
			const point = `${known(i - 1) ? 'L' : 'M'}${(i * step).toFixed(1)} ${y.toFixed(1)}`;
			return known(i - 1) || known(i + 1) ? point : `${point} h0`;
		})
		.join(' ');
}
