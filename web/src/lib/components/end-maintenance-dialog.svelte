<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { endMaintenance } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';

	type Props = { open: boolean; windowId: number; name: string; onended?: () => unknown };
	let { open = $bindable(), windowId, name, onended }: Props = $props();
	const L = t.maintenance.end;
	let busy = $state(false);
	let failed = $state(false);

	async function confirm() {
		busy = true;
		failed = !(await endMaintenance(windowId));
		busy = false;
		if (failed) return;
		open = false;
		await onended?.();
	}
</script>

<Dialog.Root bind:open onOpenChange={() => (failed = false)}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title class="pr-8 leading-snug wrap-anywhere">{L.title(name)}</Dialog.Title>
			<Dialog.Description>{L.body}</Dialog.Description>
		</Dialog.Header>
		{#if failed}<p role="alert" class="text-destructive">{L.failed}</p>{/if}
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (open = false)}>{t.monitor.cancel}</Button>
			<Button disabled={busy} onclick={confirm}>{L.action}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
