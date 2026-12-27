<script lang="ts">
	import CircleQuestionMark from '@lucide/svelte/icons/circle-question-mark';
	import LogOut from '@lucide/svelte/icons/log-out';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import AppLogo from '#lib/components/app-logo.svelte';
	import LanguageToggle from '#lib/components/language-toggle.svelte';
	import StatusBadge from '#lib/components/status-badge.svelte';
	import ThemeToggle from '#lib/components/theme-toggle.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { isCurrentPage } from '#lib/current-page.js';
	import { problemsOf } from '#lib/live-status.js';
	import { pinnedShown, shownStatus } from '#lib/monitor-list.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { navGroups } from '#lib/nav.js';
	import { statusLook } from '#lib/status-look.js';
	import { locale, t } from '#lib/strings.js';

	// onnavigate closes the drawer on small screens.
	type Props = { username: string; onlogout: () => void; onnavigate?: () => void };
	let { username, onlogout, onnavigate }: Props = $props();

	const uid = $props.id(); // the menu is in the page twice: here and in the drawer
	const path = $derived(page.url.pathname);
	// While the statuses are old: their count without a colour, or a question mark for "all up".
	const old = $derived(monitors.old && monitors.items.length > 0);
	const problem = $derived(problemsOf(monitors.counts).at(0));
	const pins = $derived(pinnedShown(monitors.items, locale));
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
	<nav aria-label={t.nav.main} class="grid grid-cols-1 gap-5 overflow-y-auto px-3">
		{#each navGroups as g (g.label)}
			<div>
				<p class="px-2.5 pb-1.5 text-xs text-muted-foreground">{g.label}</p>
				<ul class="grid gap-0.5">
					{#each g.links as link (link.href)}
						<li>
							<a
								href={link.href}
								aria-current={isCurrentPage(path, link.href) ? 'page' : undefined}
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
		<!-- Last, so that a pin does not move the pages above. -->
		{#if pins.total}
			<div>
				<p id="{uid}-pinned" class="px-2.5 pb-1.5 text-xs text-muted-foreground">
					{t.monitor.pinned}
				</p>
				<ul aria-labelledby="{uid}-pinned" class="grid grid-cols-1 gap-0.5 pb-3">
					{#each pins.shown as m (m.id)}
						{const href = $derived(resolve('/monitors/[id]', { id: String(m.id) }))}
						{const look = $derived(old ? statusLook.paused : statusLook[shownStatus(m)])}
						{const Icon = $derived(old ? CircleQuestionMark : look.icon)}
						{const word = $derived(t.status[shownStatus(m)])}
						<li>
							<a
								{href}
								aria-current={path === href ? 'page' : undefined}
								title={m.name}
								onclick={onnavigate}
								class="flex h-11 items-center gap-2.5 rounded-md px-2.5 text-sm text-muted-foreground hover:bg-muted hover:text-sidebar-foreground aria-[current=page]:bg-sidebar-accent aria-[current=page]:font-medium aria-[current=page]:text-sidebar-foreground lg:h-9"
							>
								<Icon class="size-4 shrink-0 {look.cls}" aria-hidden="true" />
								<span class="min-w-0 truncate">{m.name}</span>
								<span class="sr-only">{old ? t.live.lastKnown(word) : word}</span>
							</a>
						</li>
					{/each}
					{#if pins.total > pins.shown.length}
						<li>
							<a
								href={resolve('/monitors?pinned=1')}
								onclick={onnavigate}
								class="flex h-11 items-center rounded-md px-2.5 text-sm text-link hover:bg-muted lg:h-9"
							>
								{t.monitor.allPinned(pins.total)}
							</a>
						</li>
					{/if}
				</ul>
			</div>
		{/if}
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
