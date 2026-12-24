<script lang="ts">
	import Search from '@lucide/svelte/icons/search';
	import { Button } from '#lib/components/ui/button/index.js';
	import { isMac, search } from '#lib/search-box.svelte.js';
	import { t } from '#lib/strings.js';
</script>

<!-- An icon on phones, and like a field where there is room. -->
<Button
	variant="outline"
	class="text-muted-foreground max-sm:size-11 max-sm:border-transparent max-sm:bg-transparent max-sm:p-0 max-sm:shadow-none sm:h-8 dark:max-sm:border-transparent dark:max-sm:bg-transparent"
	aria-label={t.search.open}
	aria-haspopup="dialog"
	aria-expanded={search.open}
	aria-keyshortcuts={isMac ? 'Meta+K' : 'Control+K'}
	onclick={() => (search.open = true)}
>
	<Search aria-hidden="true" />
	<span class="mr-4 font-normal max-sm:hidden lg:max-xl:hidden">{t.search.short}</span>
	<kbd class="font-sans text-xs max-sm:hidden">{isMac ? '⌘K' : 'Ctrl K'}</kbd>
</Button>
