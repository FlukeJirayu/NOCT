// Groups containers by Compose project, by name; those without one come last.
export function groupByProject<T extends { project: string }>(
	items: T[]
): { project: string; items: T[] }[] {
	return Object.entries(Object.groupBy(items, (c) => c.project))
		.map(([project, items]) => ({ project, items: items ?? [] }))
		.sort((a, b) => Number(!a.project) - Number(!b.project) || a.project.localeCompare(b.project));
}

// How a container is shown. A stopped container is 'paused' (grey), not red: Docker's
// state cannot tell a planned stop from a crash, and red is kept for what a monitor
// reports as down.
export function containerKind(c: {
	state: string;
	health?: string | null;
}): 'up' | 'pending' | 'paused' {
	if (c.state === 'running' && c.health !== 'unhealthy' && c.health !== 'starting') return 'up';
	if (c.state === 'running' || c.state === 'restarting') return 'pending';
	return 'paused';
}

export type ContainerKind = ReturnType<typeof containerKind>;

// The containers page's filters. project undefined keeps every project; '' keeps the
// containers that have none.
type ContainerFilter = { q: string; kind: ContainerKind | null; project?: string };

export function filterContainers<
	T extends { name: string; image: string; project: string; state: string; health?: string | null }
>(items: T[], f: ContainerFilter): T[] {
	const q = f.q.trim().toLowerCase();
	return items.filter(
		(c) =>
			(!q || (c.name + ' ' + c.image).toLowerCase().includes(q)) &&
			(!f.kind || containerKind(c) === f.kind) &&
			(f.project === undefined || c.project === f.project)
	);
}

// Whether a project's box on the containers page is open: only when the user opened it, or
// when a filter is on, so that what it found can be seen.
export function groupOpen(
	opened: Record<string, boolean>,
	project: string,
	f: ContainerFilter
): boolean {
	return !!f.q.trim() || f.kind !== null || f.project !== undefined || opened[project] === true;
}

type Named = { project: string; name: string };
type CardContainer = Named & { state: string; health?: string | null };
// Running, but its RAM use needs a look.
export type RamWarning = Named & { reason: 'nearLimit' | 'growing' };

type ContainerCondition =
	'running' | 'stopped' | 'idle' | 'restarting' | 'unhealthy' | 'starting' | RamWarning['reason'];

function conditionOf(c: CardContainer, warnings: RamWarning[]): ContainerCondition {
	const kind = containerKind(c);
	if (kind === 'paused') return c.state === 'exited' ? 'stopped' : 'idle';
	if (kind === 'up') return find(warnings, c)?.reason ?? 'running';
	if (c.state === 'restarting') return 'restarting';
	return c.health === 'unhealthy' ? 'unhealthy' : 'starting';
}

const find = <T extends Named>(list: T[], c: Named) =>
	list.find((x) => x.project === c.project && x.name === c.name);

export const conditionKind = (c: ContainerCondition): ContainerKind =>
	c === 'running' ? 'up' : c === 'stopped' || c === 'idle' ? 'paused' : 'pending';

const cellRank = { pending: 0, up: 1, paused: 2 };

// The overview's project cards: those with a container that needs a look first, then by
// name; the containers without a project last. RAM does not decide the order: it changes
// every minute, and cards must not trade places under the pointer. In a card the containers
// that need a look come first, so cutting the list never hides them behind healthy ones.
// usedBytes adds up the containers that were read; expected is how many should have been
// (only running and paused ones use RAM).
export function projectCards<T extends CardContainer>(
	containers: T[],
	memory: (Named & { usedBytes: number })[],
	warnings: RamWarning[]
) {
	return groupByProject(containers)
		.map(({ project, items: members }) => {
			const items = members
				.map((c) => ({ ...c, condition: conditionOf(c, warnings) }))
				.sort(
					(a, b) => cellRank[conditionKind(a.condition)] - cellRank[conditionKind(b.condition)]
				);
			const counts: Partial<Record<ContainerCondition, number>> = {};
			for (const c of items) counts[c.condition] = (counts[c.condition] ?? 0) + 1;
			const measurable = items.filter((c) => c.state === 'running' || c.state === 'paused');
			const readings = measurable.flatMap((c) => find(memory, c) ?? []);
			return {
				project,
				items,
				counts,
				problem: items.some((c) => conditionKind(c.condition) === 'pending'),
				usedBytes: readings.reduce((n, m) => n + m.usedBytes, 0),
				read: readings.length,
				expected: measurable.length
			};
		})
		.sort(
			(a, b) => Number(!a.project) - Number(!b.project) || Number(b.problem) - Number(a.problem)
		);
}

// The projects the user chose for the overview, as localStorage keeps them; '' stands for the
// containers without a project. null is no choice; what cannot be read counts as none.
export function parseProjectChoice(stored: string | null): string[] | null {
	try {
		const v: unknown = JSON.parse(stored ?? 'null');
		return Array.isArray(v) && v.every((p) => typeof p === 'string') ? v : null;
	} catch {
		return null;
	}
}

// Which of projectCards' cards the overview shows. Without a choice: the first max projects and
// the containers without one. gone counts the chosen projects that Docker does not have now.
export function chooseCards<T extends { project: string; problem: boolean }>(
	cards: T[],
	choice: string[] | null,
	max: number
) {
	const isShown = (c: T, i: number) =>
		choice ? choice.includes(c.project) : !c.project || i < max; // it comes last
	const hidden = cards.filter((c, i) => !isShown(c, i));
	return {
		shown: cards.filter(isShown),
		hidden: hidden.length,
		hiddenProblems: hidden.filter((c) => c.problem).length,
		gone: (choice ?? []).filter((p) => p && !cards.some((c) => c.project === p)).length
	};
}

// The containers a new group monitor of a project checks: the running ones, because a
// finished one-off job would keep the group down. All of them when none runs.
export function groupMembers(containers: (Named & { state: string })[], project: string): string[] {
	const all = containers.filter((c) => c.project === project);
	const running = all.filter((c) => c.state === 'running');
	return (running.length ? running : all).map((c) => c.name);
}

// The containers of a docker monitor, from the target text of the monitor list. A container
// name cannot hold a comma.
function monitored(m: { type: string; target: string }): string[] {
	return m.type === 'docker' && m.target.startsWith('container ')
		? m.target.slice('container '.length).split(', ')
		: [];
}

// What "one monitor per project" would do for each Compose project. monitorId is the group
// the project already has, by the rule the server uses when a new container joins a group:
// a docker monitor of several containers of which those that exist are all in the project.
// A project of one container counts as covered by a monitor of that container. singles are
// the monitors that check just one member, which the new group makes redundant.
export function groupPlans(
	containers: (Named & { state: string })[],
	monitors: { id: number; type: string; target: string }[]
) {
	const projectOf = new Map(containers.map((c) => [c.name, c.project]));
	const checks = monitors.map((m) => ({ id: m.id, names: monitored(m) }));
	return groupByProject(containers)
		.filter((g) => g.project)
		.map(({ project }) => {
			const members = groupMembers(containers, project);
			const group = checks.find(({ names }) => {
				const known = names.filter((n) => projectOf.has(n));
				const whole = names.length > 1 || members.length === 1;
				return whole && known.length > 0 && known.every((n) => projectOf.get(n) === project);
			});
			return {
				project,
				members,
				monitorId: group?.id ?? null,
				singles: group
					? []
					: checks
							.filter(({ names }) => names.length === 1 && members.includes(names[0]))
							.map((c) => c.id)
			};
		});
}
