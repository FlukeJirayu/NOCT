<script lang="ts">
	import './layout.css';
	import favicon from '#lib/assets/favicon.svg';
	import { goto, invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import Menu from '@lucide/svelte/icons/menu';
	import { api } from '#lib/api/client.js';
	import AppLogo from '#lib/components/app-logo.svelte';
	import AppNav from '#lib/components/app-nav.svelte';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import LanguageToggle from '#lib/components/language-toggle.svelte';
	import LiveStatus from '#lib/components/live-status.svelte';
	import SearchDialog from '#lib/components/search-dialog.svelte';
	import SearchTrigger from '#lib/components/search-trigger.svelte';
	import ThemeToggle from '#lib/components/theme-toggle.svelte';
	import { monitors } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';
	import type { LayoutProps } from './$types';

	let { data, children }: LayoutProps = $props();
	let menuOpen = $state(false);

	// One live list for every page. A boolean: data.user is a new object on every navigation.
	const signedIn = $derived(!!data.user);
	$effect(() => {
		if (signedIn) return monitors.use();
	});

	async function logout() {
		menuOpen = false;
		await api.POST('/auth/logout');
		await invalidateAll();
		await goto(resolve('/login'));
	}
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
	<title>NOCT</title>
</svelte:head>

{#if data.user}
	<!-- Here and not in the chip, so that moving to another page does not lose it. -->
	<p class="sr-only" aria-live="polite">{monitors.text}</p>
	<div class="lg:grid lg:grid-cols-[15rem_minmax(0,1fr)]">
		<aside class="sticky top-0 hidden h-dvh border-r border-sidebar-border lg:block">
			<AppNav username={data.user.username} onlogout={logout} />
		</aside>
		<header class="flex h-14 items-center gap-2 border-b bg-sidebar px-2 sm:px-4 lg:hidden">
			<Button
				variant="ghost"
				size="icon"
				aria-label={t.nav.open}
				aria-haspopup="dialog"
				onclick={() => (menuOpen = true)}
			>
				<Menu />
			</Button>
			<!-- Only the mark on phones: the status next to it can be long. -->
			<a
				href={resolve('/')}
				class="shrink-0 rounded-sm max-[27rem]:[&_img]:w-10.5 max-[27rem]:[&_img]:object-cover max-[27rem]:[&_img]:object-left"
				aria-label={t.appName}
			>
				<AppLogo />
			</a>
			<div class="ml-auto flex min-w-0 items-center gap-1 sm:gap-3">
				<SearchTrigger /><LiveStatus />
			</div>
		</header>
		<div class="min-w-0">{@render children()}</div>
	</div>
	<Dialog.Root bind:open={menuOpen}>
		<Dialog.Content
			class="top-0 left-0 h-dvh w-64 max-w-none translate-x-0 translate-y-0 grid-rows-[minmax(0,1fr)] gap-0 rounded-none p-0 sm:max-w-none data-open:zoom-in-100 data-open:slide-in-from-left data-closed:zoom-out-100 data-closed:slide-out-to-left"
		>
			<Dialog.Title class="sr-only">{t.nav.main}</Dialog.Title>
			<AppNav
				username={data.user.username}
				onlogout={logout}
				onnavigate={() => (menuOpen = false)}
			/>
		</Dialog.Content>
	</Dialog.Root>
	<SearchDialog />
{:else}
	<div class="fixed top-3 right-3 flex gap-1"><LanguageToggle /><ThemeToggle /></div>
	{@render children()}
{/if}
