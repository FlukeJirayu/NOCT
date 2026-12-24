const COLORS = ['bg-chart-1', 'bg-chart-2', 'bg-chart-3', 'bg-chart-4'];
export const TOP = COLORS.length; // containers with a part of their own

type Bytes = { usedBytes: number };
type Container = Bytes & { name: string };

// The slot, and so the colour, of each of the biggest containers. A container keeps its
// slot when the ranking changes; a new one takes a free slot, or that of one that left.
export function keepSlots(slots: string[], containers: Container[]) {
	const names = containers.slice(0, TOP).map((c) => c.name);
	const next = [...slots];
	for (const name of names) {
		if (next.includes(name)) continue;
		if (next.length < TOP) next.push(name);
		else next[next.findIndex((s) => !names.includes(s))] = name;
	}
	return next;
}

// Who uses the server's RAM, as parts of one bar: the biggest containers, the other
// containers, everything outside containers, and what is left. containers come highest
// use first, as the API sends them; slots come from keepSlots. Without a readable host only
// the containers are compared with each other. share is the width in percent; all shares
// add up to 100. Parts of size 0 are left out.
// approximate: Docker and the host count RAM differently, so the containers can add up to
// more than the host's used RAM. Then the parts add up to more than the host has.
export function ramSegments(
	containers: Container[],
	host: (Bytes & { totalBytes: number }) | null,
	slots: string[]
) {
	const sum = (list: Bytes[]) => list.reduce((n, c) => n + c.usedBytes, 0);
	const outside = host ? host.usedBytes - sum(containers) : 0;
	const parts = [
		...containers.slice(0, TOP).map((c) => ({
			kind: 'container' as const,
			name: c.name,
			color: COLORS[slots.indexOf(c.name)],
			bytes: c.usedBytes
		})),
		{
			kind: 'others' as const,
			name: '',
			color: 'bg-foreground/55',
			bytes: sum(containers.slice(TOP))
		},
		{ kind: 'outside' as const, name: '', color: 'bg-foreground/30', bytes: outside },
		{
			kind: 'free' as const,
			name: '',
			color: 'bg-foreground/15',
			bytes: host ? host.totalBytes - host.usedBytes : 0
		}
	].filter((p) => p.bytes > 0);
	const whole = parts.reduce((n, p) => n + p.bytes, 0);
	return {
		parts: parts.map((p) => ({ ...p, share: (p.bytes / whole) * 100 })),
		approximate: outside < 0
	};
}

// The CSS of one part. A part too small to see gets 4 px, which the wider parts give up.
export const partStyle = (share: number) => `width: ${share}%; min-width: 4px`;
