<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import Moon from '@lucide/svelte/icons/moon';
	import Sun from '@lucide/svelte/icons/sun';
	import { t } from '#lib/strings.js';
	import { setDark, theme } from '#lib/theme.svelte.js';

	const dark = $derived(theme.dark);

	function toggle() {
		setDark(!dark);
	}
</script>

<Button
	variant="ghost"
	size="icon"
	onclick={toggle}
	aria-label={dark ? t.theme.light : t.theme.dark}
>
	{#if dark}<Sun />{:else}<Moon />{/if}
</Button>
