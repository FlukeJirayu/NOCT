// The time axis with a hole in the data (Noct was off, the monitor was paused) marked by an
// empty time on both sides, so the line and its fill break there. `src` is the index in
// `times`, or null for such an empty time. `spacing` is the normal time before point i.
export function withGaps(times: number[], spacing: (i: number) => number) {
	const xs: number[] = [];
	const src: (number | null)[] = [];
	times.forEach((x, i) => {
		const step = spacing(i);
		if (i > 0 && x - times[i - 1] > 2.5 * step) {
			xs.push(times[i - 1] + step, x - step);
			src.push(null, null);
		}
		xs.push(x);
		src.push(i);
	});
	return { xs, src };
}

// The point to read at time x: `nearest`, or null in a hole and outside the data, where the
// nearest point says nothing about x. `reach` is the least distance that still counts.
export function pointAt(
	{ xs, src }: ReturnType<typeof withGaps>,
	nearest: number,
	x: number,
	reach: number
): number | null {
	if (src[nearest] === null) {
		const beside = src[nearest - 1] == null ? nearest + 1 : nearest - 1;
		return Math.abs(xs[beside] - x) <= reach ? beside : null;
	}
	const last = xs.length - 1;
	const edge = x < xs[0] ? xs[1] - xs[0] : x > xs[last] ? xs[last] - xs[last - 1] : Infinity;
	return Math.abs(xs[nearest] - x) <= Math.max(reach, edge || 0) ? nearest : null;
}

// The normal time before each check. An interval that was longer in the past shows as two
// equal gaps in a row; a single long gap beside this one may be a hole too, so it proves
// nothing.
export function checkSpacing(times: number[], step: number) {
	const gap = (i: number) => times[i] - times[i - 1] || 0;
	return (i: number) =>
		Math.max(step, Math.min(gap(i - 1), gap(i - 2)), Math.min(gap(i + 1), gap(i + 2)));
}

// Points without a neighbour. No line reaches them, so they need a dot.
export const lonePoints = (ys: (number | null)[]) =>
	ys.flatMap((y, i) => (y != null && ys[i - 1] == null && ys[i + 1] == null ? [i] : []));

// The time a failed check stands for: until the next check, or for the last one `step` long
// but not past `to`, the end of the chart. At least `least` long, so that it can be seen.
export function failedBand(xs: number[], i: number, step: number, to: number, least: number) {
	const start = Math.min(xs[i], to - least);
	const end = Math.min(xs[i + 1] ?? xs[i] + step, to);
	return [start, Math.max(end, start + least)] as const;
}
