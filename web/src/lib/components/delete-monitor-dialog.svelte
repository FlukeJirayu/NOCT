<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { t } from '#lib/strings.js';

	type Props = { name: string; open: boolean; ondelete: () => Promise<void> };
	let { name, open = $bindable(), ondelete }: Props = $props();
	let typed = $state('');
	let busy = $state(false);

	async function confirm() {
		busy = true;
		try {
			await ondelete();
			open = false;
		} finally {
			busy = false;
		}
	}
</script>

<!-- Deleting needs the monitor name typed in. -->
<Dialog.Root bind:open onOpenChange={() => (typed = '')}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>{t.monitor.deleteTitle(name)}</Dialog.Title>
			<Dialog.Description>{t.monitor.deleteBody}</Dialog.Description>
		</Dialog.Header>
		<div class="grid gap-2">
			<Label for="confirm-name" class="sr-only">{t.monitor.fields.name}</Label>
			<Input id="confirm-name" bind:value={typed} placeholder={name} autocomplete="off" />
		</div>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (open = false)}>{t.monitor.cancel}</Button>
			<Button variant="destructive" disabled={typed !== name || busy} onclick={confirm}>
				{t.monitor.deleteConfirm}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
