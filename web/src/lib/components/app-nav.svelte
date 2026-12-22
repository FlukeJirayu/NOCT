<script lang="ts">
	import Activity from '@lucide/svelte/icons/activity';
	import Bell from '@lucide/svelte/icons/bell';
	import Container from '@lucide/svelte/icons/container';
	import LayoutDashboard from '@lucide/svelte/icons/layout-dashboard';
	import MemoryStick from '@lucide/svelte/icons/memory-stick';
	import LogOut from '@lucide/svelte/icons/log-out';
	import Settings from '@lucide/svelte/icons/settings';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import AppLogo from '#lib/components/app-logo.svelte';
	import ThemeToggle from '#lib/components/theme-toggle.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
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
</script>

<div
	class="flex h-full flex-col bg-sidebar bg-[radial-gradient(24rem_18rem_at_0_0,color-mix(in_oklab,var(--sidebar-primary)_14%,transparent),transparent)] text-sidebar-foreground"
>
	<a
		href={resolve('/')}
		class="mx-6 my-6 self-start rounded-sm"
		aria-label={t.appName}
		onclick={onnavigate}
	>
		<AppLogo />
	</a>
	<nav aria-label={t.nav.main} class="grid gap-6 overflow-y-auto">
		{#each groups as g (g.label)}
			<div>
				<p class="px-6 pb-2 text-xs text-muted-foreground">{g.label}</p>
				<ul>
					{#each g.links as link (link.href)}
						<li>
							<a
								href={link.href}
								aria-current={path === link.href || (link.under && path.startsWith(link.under))
									? 'page'
									: undefined}
								onclick={onnavigate}
								class="flex h-11 items-center gap-3 border-l-2 border-transparent px-[1.375rem] text-sm text-muted-foreground -outline-offset-2 hover:text-sidebar-foreground aria-[current=page]:border-sidebar-primary aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-medium aria-[current=page]:text-sidebar-foreground"
							>
								<link.icon class="size-4.5" aria-hidden="true" />{link.label}
							</a>
						</li>
					{/each}
				</ul>
			</div>
		{/each}
	</nav>
	<div class="mt-auto flex items-center gap-1 border-t border-sidebar-border py-3 pr-3 pl-6">
		<p class="min-w-0 flex-1 truncate text-sm" title={t.loggedInAs(username)}>
			<span class="sr-only">{t.loggedInAs('')}</span>{username}
		</p>
		<ThemeToggle />
		<Button variant="ghost" size="icon" onclick={onlogout} aria-label={t.logout} title={t.logout}>
			<LogOut />
		</Button>
	</div>
</div>
