<script lang="ts">
	import './layout.css';
	import favicon from '#lib/assets/favicon.svg';
	import { goto, invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { api } from '#lib/api/client.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import ThemeToggle from '#lib/components/theme-toggle.svelte';
	import { t } from '#lib/strings.js';
	import type { LayoutProps } from './$types';

	let { data, children }: LayoutProps = $props();

	async function logout() {
		await api.POST('/auth/logout');
		await invalidateAll();
		await goto(resolve('/login'));
	}
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
</svelte:head>

{#if data.user}
	<header class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-2">
		<a href={resolve('/')} class="shrink-0" aria-label={t.appName}>
			<img
				src="/brand/noct-wide.svg"
				alt=""
				width="96"
				height="30"
				class="h-7.5 w-auto dark:hidden"
			/>
			<img
				src="/brand/noct-wide-dark.svg"
				alt=""
				width="96"
				height="30"
				class="hidden h-7.5 w-auto dark:block"
			/>
		</a>
		<nav aria-label={t.nav.main} class="flex gap-1 text-sm whitespace-nowrap">
			{#each [{ href: resolve('/'), label: t.nav.monitors }, { href: resolve('/containers'), label: t.nav.containers }, { href: resolve('/notifications'), label: t.nav.notifications }, { href: resolve('/settings'), label: t.nav.settings }] as link (link.href)}
				<a
					href={link.href}
					aria-current={page.url.pathname === link.href ||
					(link.href !== resolve('/') && page.url.pathname.startsWith(link.href + '/'))
						? 'page'
						: undefined}
					class="rounded-md px-2 py-1 text-muted-foreground hover:text-foreground aria-[current=page]:font-medium aria-[current=page]:text-primary"
				>
					{link.label}
				</a>
			{/each}
		</nav>
		<!-- the name hides on phones so the header fits 375px -->
		<span class="ml-auto hidden text-sm text-muted-foreground sm:inline">
			{t.loggedInAs(data.user.username)}
		</span>
		<Button variant="ghost" size="sm" class="ml-auto sm:ml-0" onclick={logout}>{t.logout}</Button>
		<ThemeToggle />
	</header>
{:else}
	<div class="fixed top-3 right-3"><ThemeToggle /></div>
{/if}

{@render children()}
