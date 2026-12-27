import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	chooseCards,
	containerKind,
	filterContainers,
	groupMembers,
	groupOpen,
	groupPlans,
	parseProjectChoice,
	projectCards
} from './containers.ts';

void test('containerKind keeps red out: stopped is paused, struggling is pending', () => {
	assert.equal(containerKind({ state: 'running' }), 'up');
	assert.equal(containerKind({ state: 'running', health: 'healthy' }), 'up');
	assert.equal(containerKind({ state: 'running', health: 'unhealthy' }), 'pending');
	assert.equal(containerKind({ state: 'running', health: 'starting' }), 'pending');
	assert.equal(containerKind({ state: 'restarting' }), 'pending');
	for (const state of ['exited', 'created', 'paused', 'dead'])
		assert.equal(containerKind({ state }), 'paused');
});

void test('filterContainers combines search, state and project', () => {
	const items = [
		{ name: 'shop-web-1', image: 'nginx:1.27', project: 'shop', state: 'running' },
		{ name: 'shop-db-1', image: 'postgres:17', project: 'shop', state: 'exited' },
		{ name: 'blog-web-1', image: 'nginx:1.27', project: 'blog', state: 'restarting' },
		{ name: 'cron', image: 'alpine', project: '', state: 'running' }
	];
	const names = (f: Parameters<typeof filterContainers>[1]) =>
		filterContainers(items, f).map((c) => c.name);
	assert.deepEqual(names({ q: '', kind: null }), ['shop-web-1', 'shop-db-1', 'blog-web-1', 'cron']);
	assert.deepEqual(names({ q: ' NGINX ', kind: null }), ['shop-web-1', 'blog-web-1']);
	assert.deepEqual(names({ q: '', kind: 'paused' }), ['shop-db-1']);
	assert.deepEqual(names({ q: '', kind: 'pending' }), ['blog-web-1']);
	assert.deepEqual(names({ q: '', kind: null, project: 'shop' }), ['shop-web-1', 'shop-db-1']);
	assert.deepEqual(names({ q: '', kind: null, project: '' }), ['cron']);
	assert.deepEqual(names({ q: 'web', kind: 'up', project: 'shop' }), ['shop-web-1']);
});

void test('groupOpen opens a project only on a click or while a filter is on', () => {
	const off = { q: '', kind: null };
	assert.equal(groupOpen({}, 'shop', off), false);
	assert.equal(groupOpen({ shop: true }, 'shop', off), true);
	assert.equal(groupOpen({ shop: true }, 'blog', off), false);
	assert.equal(groupOpen({ shop: false }, 'shop', off), false);
	assert.equal(groupOpen({}, 'constructor', off), false);
	assert.equal(groupOpen({}, 'shop', { ...off, q: ' ' }), false);
	assert.equal(groupOpen({}, 'shop', { ...off, q: 'web' }), true);
	assert.equal(groupOpen({}, 'shop', { ...off, kind: 'pending' }), true);
	// ?project=shop, and ?project= for the containers without one
	assert.equal(groupOpen({}, 'shop', { ...off, project: 'shop' }), true);
	assert.equal(groupOpen({}, '', { ...off, project: '' }), true);
});

const box = (project: string, name: string, state = 'running', health = '') => ({
	project,
	name,
	state,
	health
});
const ram = (project: string, name: string, usedBytes: number) => ({ project, name, usedBytes });

void test('projectCards puts problems first, then name, and no project last', () => {
	const cards = (big: number) =>
		projectCards(
			[
				box('', 'loose', 'restarting'),
				box('beta', 'b'),
				box('alpha', 'a'),
				box('sick', 'sick', 'running', 'unhealthy')
			],
			[ram('beta', 'b', big), ram('alpha', 'a', 10)],
			[]
		).map((c) => c.project);
	assert.deepEqual(cards(9), ['sick', 'alpha', 'beta', '']);
	assert.deepEqual(cards(11), cards(9)); // RAM does not move cards
});

void test('projectCards works with one project, only loose containers, or no list from Docker', () => {
	assert.deepEqual(
		projectCards([box('shop', 'web')], [ram('shop', 'web', 5)], []).map((c) => [
			c.project,
			c.usedBytes
		]),
		[['shop', 5]]
	);
	assert.deepEqual(
		projectCards([box('', 'web')], [], []).map((c) => c.project),
		['']
	);
	assert.deepEqual(projectCards([], [ram('shop', 'web', 5)], []), []);
});

void test('projectCards counts all 40 containers and puts the troubled ones first', () => {
	const many = Array.from({ length: 40 }, (_, i) =>
		i === 38
			? box('big', `c${i}`, 'running', 'unhealthy')
			: box('big', `c${i}`, i === 39 ? 'restarting' : i === 0 ? 'exited' : 'running')
	);
	const [card] = projectCards(
		many,
		[],
		[
			{ project: 'big', name: 'c30', reason: 'nearLimit' },
			{ project: 'big', name: 'c31', reason: 'growing' },
			{ project: 'other', name: 'c1', reason: 'nearLimit' },
			{ project: 'big', name: 'c0', reason: 'nearLimit' } // stopped since the reading
		]
	);
	assert.deepEqual(card.counts, {
		running: 35,
		stopped: 1,
		restarting: 1,
		unhealthy: 1,
		nearLimit: 1,
		growing: 1
	});
	assert.deepEqual(
		card.items.slice(0, 5).map((c) => c.name),
		['c30', 'c31', 'c38', 'c39', 'c1']
	);
	assert.equal(card.items.at(-1)?.name, 'c0');
});

void test('projectCards treats a container near its RAM limit as a problem', () => {
	const cards = projectCards(
		[box('a', 'web'), box('b', 'web')],
		[],
		[{ project: 'b', name: 'web', reason: 'nearLimit' }]
	);
	assert.deepEqual(
		cards.map((c) => [c.project, c.problem]),
		[
			['b', true],
			['a', false]
		]
	);
});

void test('projectCards keeps equal container names in two projects apart', () => {
	const cards = projectCards(
		[box('one', 'web'), box('two', 'web')],
		[ram('one', 'web', 7), ram('two', 'web', 3)],
		[]
	);
	assert.deepEqual(
		cards.map((c) => [c.project, c.items.length, c.usedBytes]),
		[
			['one', 1, 7],
			['two', 1, 3]
		]
	);
});

void test('projectCards: all stopped is no problem and expects no RAM', () => {
	const [card] = projectCards([box('job', 'a', 'exited'), box('job', 'b', 'created')], [], []);
	assert.equal(card.problem, false);
	assert.deepEqual(card.counts, { stopped: 1, idle: 1 });
	assert.equal(card.expected, 0);
});

void test('projectCards tells how many containers have a RAM reading', () => {
	const items = [box('shop', 'web'), box('shop', 'db', 'paused'), box('shop', 'job', 'exited')];
	const [none] = projectCards(items, [], []);
	assert.deepEqual([none.read, none.expected], [0, 2]);
	const [some] = projectCards(items, [ram('shop', 'web', 6), ram('shop', 'job', 9)], []);
	assert.deepEqual([some.read, some.expected, some.usedBytes], [1, 2, 6]);
});

// p1 has a problem, so it comes first; the containers without a project come last.
const choices = [
	{ project: 'p1', problem: true },
	...Array.from({ length: 9 }, (_, i) => ({ project: `p${i + 2}`, problem: false })),
	{ project: '', problem: false }
];
const pick = (choice: string[] | null, cards = choices) => {
	const { shown, ...rest } = chooseCards(cards, choice, 6);
	return { shown: shown.map((c) => c.project), ...rest };
};

void test('chooseCards without a choice shows the first ones and those without a project', () => {
	assert.deepEqual(pick(null), {
		shown: ['p1', 'p2', 'p3', 'p4', 'p5', 'p6', ''],
		hidden: 4,
		hiddenProblems: 0,
		gone: 0
	});
	assert.deepEqual(pick(null, choices.slice(0, 6)).hidden, 0);
});

void test('chooseCards shows every chosen project in the usual order, without the cap', () => {
	assert.deepEqual(pick(['p3']), { shown: ['p3'], hidden: 10, hiddenProblems: 1, gone: 0 });
	const nine = ['p10', 'p9', 'p8', 'p7', 'p6', 'p5', 'p4', 'p3', 'p1'];
	assert.deepEqual(pick(nine), {
		shown: ['p1', 'p3', 'p4', 'p5', 'p6', 'p7', 'p8', 'p9', 'p10'],
		hidden: 2,
		hiddenProblems: 0,
		gone: 0
	});
});

void test('chooseCards shows the containers without a project only when they are chosen', () => {
	assert.deepEqual(pick(['', 'p2']).shown, ['p2', '']);
	assert.deepEqual(pick(['p2']).shown, ['p2']);
	assert.equal(pick(['', 'p1'], choices.slice(0, 1)).gone, 0);
});

void test('chooseCards counts chosen projects that are gone; an empty choice shows nothing', () => {
	assert.deepEqual(pick(['old', 'p2']), {
		shown: ['p2'],
		hidden: 10,
		hiddenProblems: 1,
		gone: 1
	});
	assert.deepEqual(pick([]), { shown: [], hidden: 11, hiddenProblems: 1, gone: 0 });
});

void test('parseProjectChoice reads a list of names and takes anything else as no choice', () => {
	assert.deepEqual(parseProjectChoice('["shop",""]'), ['shop', '']);
	assert.deepEqual(parseProjectChoice('[]'), []);
	for (const bad of [null, '', 'shop', '[', 'null', '{}', '"shop"', '3', '[1]', '["a",null]'])
		assert.equal(parseProjectChoice(bad), null, String(bad));
});

const fleet = [
	{ project: 'shop', name: 'shop-web-1', state: 'running' },
	{ project: 'shop', name: 'shop-db-1', state: 'running' },
	{ project: 'shop', name: 'shop-migrate-1', state: 'exited' },
	{ project: 'blog', name: 'blog-1', state: 'running' },
	{ project: 'jobs', name: 'jobs-1', state: 'exited' },
	{ project: '', name: 'proxy', state: 'running' }
];
const docker = (id: number, ...names: string[]) => ({
	id,
	type: 'docker',
	target: `container ${names.join(', ')}`
});

void test('groupMembers takes the running containers, or all when none runs', () => {
	assert.deepEqual(groupMembers(fleet, 'shop'), ['shop-web-1', 'shop-db-1']);
	assert.deepEqual(groupMembers(fleet, 'jobs'), ['jobs-1']);
});

void test('groupPlans lists the single monitors a new group replaces', () => {
	const plans = groupPlans(fleet, [
		docker(1, 'shop-web-1'),
		docker(2, 'shop-migrate-1'), // not a member: it does not run
		docker(3, 'proxy'),
		{ id: 4, type: 'http', target: 'container shop-db-1' }
	]);
	assert.deepEqual(plans, [
		{ project: 'blog', members: ['blog-1'], monitorId: null, singles: [] },
		{ project: 'jobs', members: ['jobs-1'], monitorId: null, singles: [] },
		{ project: 'shop', members: ['shop-web-1', 'shop-db-1'], monitorId: null, singles: [1] }
	]);
});

void test('groupPlans finds the group a project has, as the server would', () => {
	const byId = (monitors: Parameters<typeof groupPlans>[1]) =>
		Object.fromEntries(groupPlans(fleet, monitors).map((p) => [p.project, p.monitorId]));
	// Several containers of one project; one that is gone does not matter.
	assert.equal(byId([docker(1, 'shop-web-1', 'shop-old-1')]).shop, 1);
	assert.deepEqual(
		groupPlans(fleet, [docker(1, 'shop-web-1', 'shop-db-1'), docker(2, 'shop-web-1')])[2].singles,
		[]
	);
	// A group mixed from two projects belongs to neither.
	assert.deepEqual(byId([docker(1, 'shop-web-1', 'blog-1')]), {
		blog: null,
		jobs: null,
		shop: null
	});
	// One container: a group only for a project that has just that one.
	assert.deepEqual(byId([docker(1, 'blog-1'), docker(2, 'shop-web-1')]), {
		blog: 1,
		jobs: null,
		shop: null
	});
	// Nothing of the group exists now.
	assert.equal(byId([docker(1, 'gone-1', 'gone-2')]).shop, null);
});
