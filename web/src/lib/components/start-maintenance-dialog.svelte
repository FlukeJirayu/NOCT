<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { untilText } from '#lib/maintenance.js';
	import { startMaintenance } from '#lib/monitors.svelte.js';
	import { t } from '#lib/strings.js';

	type Props = {
		open: boolean;
		targets: { id: number; name: string }[];
		onstarted?: () => void;
		onCloseAutoFocus?: (e: Event) => void;
	};
	let { open = $bindable(), targets, onstarted, onCloseAutoFocus }: Props = $props();
	const L = t.maintenance.start;
	const uid = $props.id();

	const MAX = 7 * 24 * 60;
	const presets = [
		{ minutes: 15, text: t.span.minutes(15) },
		{ minutes: 60, text: t.span.hours(1) },
		{ minutes: 240, text: t.span.hours(4) }
	];
	let preset = $state<number | null>(60); // null = custom
	let custom = $state<number | null>(30);
	let busy = $state(false);
	let error = $state('');
	const minutes = $derived(preset ?? custom);
	const valid = $derived(
		minutes !== null && Number.isInteger(minutes) && minutes >= 1 && minutes <= MAX
	);

	let now = $state(Date.now());
	$effect(() => {
		if (!open) return;
		preset = 60;
		custom = 30;
		error = '';
		now = Date.now();
		const timer = setInterval(() => (now = Date.now()), 5000);
		return () => clearInterval(timer);
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (busy || !valid || minutes === null) return;
		busy = true;
		error = '';
		const result = await startMaintenance(
			targets.map((m) => m.id),
			minutes
		);
		busy = false;
		if (result.error) {
			error = result.error;
			return;
		}
		onstarted?.();
		open = false;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90dvh] overflow-y-auto" {onCloseAutoFocus}>
		<form onsubmit={submit} novalidate class="grid grid-cols-1 gap-6">
			<Dialog.Header>
				<Dialog.Title class="pr-8 leading-snug wrap-anywhere">
					{targets.length === 1 ? L.title(targets[0].name) : L.titleMany(targets.length)}
				</Dialog.Title>
				<Dialog.Description>{L.body}</Dialog.Description>
			</Dialog.Header>
			{#if error}<p role="alert" class="wrap-anywhere text-destructive">{error}</p>{/if}
			<div class="grid gap-3">
				<div role="group" aria-label={L.length} class="flex flex-wrap gap-2">
					{#each presets as p (p.minutes)}
						<Button
							variant={preset === p.minutes ? 'default' : 'outline'}
							aria-pressed={preset === p.minutes}
							onclick={() => (preset = p.minutes)}
						>
							{p.text}
						</Button>
					{/each}
					<Button
						variant={preset === null ? 'default' : 'outline'}
						aria-pressed={preset === null}
						onclick={() => (preset = null)}
					>
						{L.custom}
					</Button>
				</div>
				{#if preset === null}
					<div class="grid gap-2">
						<Label for="{uid}-minutes">{L.minutes}</Label>
						<Input
							id="{uid}-minutes"
							type="number"
							inputmode="numeric"
							min="1"
							max={MAX}
							bind:value={custom}
							aria-invalid={!valid}
							aria-describedby="{uid}-ends"
						/>
					</div>
				{/if}
				<p id="{uid}-ends" aria-live="polite" class={valid ? 'font-medium' : 'text-destructive'}>
					{valid
						? L.ends(untilText(new Date(now + (minutes ?? 0) * 60_000).toISOString(), now))
						: L.range}
				</p>
			</div>
			<Dialog.Footer>
				<Button type="button" variant="outline" onclick={() => (open = false)}>
					{t.monitor.cancel}
				</Button>
				<Button type="submit" disabled={busy || !valid}>{L.confirm}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
