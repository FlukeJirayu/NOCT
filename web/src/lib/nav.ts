import Activity from '@lucide/svelte/icons/activity';
import Bell from '@lucide/svelte/icons/bell';
import Container from '@lucide/svelte/icons/container';
import Globe from '@lucide/svelte/icons/globe';
import History from '@lucide/svelte/icons/history';
import LayoutDashboard from '@lucide/svelte/icons/layout-dashboard';
import MemoryStick from '@lucide/svelte/icons/memory-stick';
import Settings from '@lucide/svelte/icons/settings';
import Wrench from '@lucide/svelte/icons/wrench';
import { resolve } from '$app/paths';
import { t } from '#lib/strings.js';

// The pages, for the menu and the search box. `under` is a search word and has no sub-path:
// compare the address with `href`.
export const navGroups = [
	{
		label: t.nav.watch,
		links: [
			{ href: resolve('/'), under: null, label: t.nav.overview, icon: LayoutDashboard },
			{
				href: resolve('/monitors'),
				under: '/monitors/',
				label: t.nav.monitors,
				icon: Activity
			},
			{
				href: resolve('/incidents'),
				under: '/incidents/',
				label: t.nav.incidents,
				icon: History
			},
			{
				href: resolve('/maintenance'),
				under: '/maintenance/',
				label: t.nav.maintenance,
				icon: Wrench
			},
			{
				href: resolve('/containers'),
				under: '/containers/',
				label: t.nav.containers,
				icon: Container
			},
			{ href: resolve('/memory'), under: '/memory/', label: t.nav.memory, icon: MemoryStick }
		]
	},
	{
		label: t.nav.system,
		links: [
			{
				href: resolve('/notifications'),
				under: '/notifications/',
				label: t.nav.notifications,
				icon: Bell
			},
			{
				href: resolve('/status-page'),
				under: '/status-page/',
				label: t.nav.statusPage,
				icon: Globe
			},
			{ href: resolve('/settings'), under: '/settings/', label: t.nav.settings, icon: Settings }
		]
	}
];
