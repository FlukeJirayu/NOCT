<script lang="ts">
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { Button } from '#lib/components/ui/button/index.js';
	import { t } from '#lib/strings.js';

	type Props = { text: string; detail?: string; onretry: () => void };
	let { text, detail, onretry }: Props = $props();
</script>

<div class="flex flex-wrap items-center gap-3 border-b px-4 py-6 sm:px-6">
	<TriangleAlert class="size-5 shrink-0 text-status-pending" aria-hidden="true" />
	<div class="grid min-w-0 flex-1 gap-0.5" role="alert">
		<p class="font-medium">{text}</p>
		{#if detail}<p class="text-sm break-words text-muted-foreground">{detail}</p>{/if}
	</div>
	<Button variant="outline" onclick={onretry}>{t.containers.retry}</Button>
</div>
