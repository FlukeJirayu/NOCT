<script lang="ts">
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { Button } from '#lib/components/ui/button/index.js';
	import { t } from '#lib/strings.js';

	type Props = { text: string; detail?: string; onretry: () => unknown };
	let { text, detail, onretry }: Props = $props();

	let busy = $state(false);
	async function retry() {
		if (busy) return;
		busy = true;
		try {
			await onretry();
		} finally {
			busy = false;
		}
	}
</script>

<div class="flex flex-wrap items-center gap-3 px-4 py-6 sm:px-4.5">
	<TriangleAlert class="size-5 shrink-0 text-status-pending" aria-hidden="true" />
	<div class="grid min-w-0 flex-1 gap-0.5" role="alert">
		<p class="font-medium">{text}</p>
		{#if detail}<p class="text-sm break-words text-muted-foreground">{detail}</p>{/if}
	</div>
	<!-- Not disabled while it runs: that would drop the keyboard focus. -->
	<Button variant="outline" aria-disabled={busy} class="aria-disabled:opacity-50" onclick={retry}>
		{busy ? t.home.loading : t.containers.retry}
	</Button>
</div>
