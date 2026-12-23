<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import Moon from '@lucide/svelte/icons/moon';
	import Sun from '@lucide/svelte/icons/sun';
	import { t } from '#lib/strings.js';

	let dark = $state(document.documentElement.classList.contains('dark'));

	function toggle() {
		dark = !dark;
		document.documentElement.classList.toggle('dark', dark);
		localStorage.setItem('theme', dark ? 'dark' : 'light');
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
