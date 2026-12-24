<script lang="ts">
	import Activity from '@lucide/svelte/icons/activity';
	import Bell from '@lucide/svelte/icons/bell';
	import CircleQuestionMark from '@lucide/svelte/icons/circle-question-mark';
	import Container from '@lucide/svelte/icons/container';
	import History from '@lucide/svelte/icons/history';
	import LayoutDashboard from '@lucide/svelte/icons/layout-dashboard';
	import MemoryStick from '@lucide/svelte/icons/memory-stick';
	import LogOut from '@lucide/svelte/icons/log-out';
	import Settings from '@lucide/svelte/icons/settings';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import AppLogo from '#lib/components/app-logo.svelte';
	import LanguageToggle from '#lib/components/language-toggle.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import ThemeToggle from '#lib/components/theme-toggle.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';

	// onnavigate closes the drawer on small screens.
	type Props = { username: string; onlogout: () => void; onnavigate?: () => void };
	let { username, onlogout, onnavigate }: Props = $props();

	const groups = [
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
				{ href: resolve('/settings'), under: '/settings/', label: t.nav.settings, icon: Settings }
			]
		}
	];
	const path = $derived(page.url.pathname);
	// While the statuses are old: their count without a colour, or a question mark for "all up".
	const old = $derived(monitors.old && monitors.items.length > 0);
	const problem = $derived(
		monitors.counts.down ? 'down' : monitors.counts.warning ? 'warning' : null
	);
</script>

<div class="flex h-full flex-col bg-sidebar text-sidebar-foreground">
	<a
		href={resolve('/')}
		class="mx-5 my-5 self-start rounded-sm"
		aria-label={t.appName}
		onclick={onnavigate}
	>
		<AppLogo />
	</a>
	<nav aria-label={t.nav.main} class="grid gap-5 overflow-y-auto px-3">
		{#each groups as g (g.label)}
			<div>
				<p class="px-2.5 pb-1.5 text-xs text-muted-foreground">{g.label}</p>
				<ul class="grid gap-0.5">
					{#each g.links as link (link.href)}
						<li>
							<a
								href={link.href}
								aria-current={path === link.href || (link.under && path.startsWith(link.under))
									? 'page'
									: undefined}
								onclick={onnavigate}
								class="flex h-11 items-center gap-2.5 rounded-md px-2.5 text-sm text-muted-foreground hover:bg-muted hover:text-sidebar-foreground aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-medium aria-[current=page]:text-sidebar-foreground"
							>
								<link.icon class="size-4.5" aria-hidden="true" />{link.label}
								{#if link.under === '/monitors/' && (problem || old)}
									{const n = $derived(problem ? monitors.counts[problem] : 0)}
									{const words = $derived(problem ? t.live[problem](n) : t.live.up)}
									<span class="sr-only">{old ? t.live.lastKnown(words) : words}</span>
									<span class="ml-auto tabular-nums" aria-hidden="true">
										<StatusBadge
											status={old || !problem ? 'paused' : problem}
											icon={old ? CircleQuestionMark : undefined}
											text={problem ? String(n) : ''}
										/>
									</span>
								{/if}
							</a>
						</li>
					{/each}
				</ul>
			</div>
		{/each}
	</nav>
	<div class="mt-auto flex items-center gap-1 border-t border-sidebar-border py-3 pr-3 pl-5">
		<p class="min-w-0 flex-1 truncate text-sm" title={t.loggedInAs(username)}>
			<span class="sr-only">{t.loggedInAs('')}</span>{username}
		</p>
		<LanguageToggle />
		<ThemeToggle />
		<Button variant="ghost" size="icon" onclick={onlogout} aria-label={t.logout} title={t.logout}>
			<LogOut />
		</Button>
	</div>
</div>
