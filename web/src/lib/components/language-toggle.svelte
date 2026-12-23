<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import { lang, t } from '#lib/strings.js';

	// Text is chosen once when the page loads, so switching reloads it.
	function toggle() {
		localStorage.setItem('lang', lang === 'th' ? 'en' : 'th');
		location.reload();
	}
</script>

<Button
	variant="ghost"
	size="icon"
	onclick={toggle}
	aria-label={t.language.change}
	title={t.language.change}
>
	{t.language.code}
</Button>
