<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import type { groupPlans } from '#lib/containers.js';
	import { createGroups, grouping } from '#lib/group-monitors.svelte.js';
	import { t } from '#lib/strings.js';

	type Plan = ReturnType<typeof groupPlans>[number];
	const L = t.containers;

	// plans: the projects without a group monitor. open holds those the dialog offers.
	let { plans, open = $bindable(null) }: { plans: Plan[]; open?: string[] | null } = $props();
	let off = $state<Record<string, boolean>>({});
	let replace = $state(false);

	const offered = $derived(plans.filter((p) => open?.includes(p.project)));
	const chosen = $derived(offered.filter((p) => !off[p.project]));
	const singles = $derived(chosen.reduce((n, p) => n + p.singles.length, 0));

	function close() {
		open = null;
		off = {};
		replace = false;
	}
</script>

{#if grouping.result}
	<p class="panel px-4 py-3 text-sm wrap-anywhere sm:px-4.5" role="status">
		{#if grouping.result.made}{L.groupDone(grouping.result.made)}{/if}
		{#if grouping.result.failed.length}
			<span class="text-destructive">{L.groupFailed(grouping.result.failed.join(', '))}</span>
		{/if}
		{#if grouping.result.kept}<span class="text-muted-foreground">
				{L.groupKept(grouping.result.kept)}
			</span>{/if}
	</p>
{/if}

<Dialog.Root
	open={open !== null}
	onOpenChange={(on) => {
		if (!on) close();
	}}
>
	<Dialog.Content class="max-h-[90dvh] gap-4 overflow-y-auto">
		<Dialog.Header>
			<Dialog.Title class="pr-8 leading-snug">{L.groupTitle}</Dialog.Title>
			<Dialog.Description>{L.groupBody}</Dialog.Description>
		</Dialog.Header>
		<div
			role="group"
			aria-label={L.groupTitle}
			class="max-h-76 overflow-y-auto rounded-md border px-3 py-1"
		>
			{#each offered as p (p.project)}
				<div class="flex items-start gap-2.5 py-2">
					<Checkbox
						id="group-{p.project}"
						checked={!off[p.project]}
						onCheckedChange={(on) => (off[p.project] = !on)}
					/>
					<Label
						for="group-{p.project}"
						class="grid min-w-0 flex-1 gap-0.5 leading-snug font-normal"
					>
						<span class="wrap-anywhere">{p.project}</span>
						<span class="text-xs text-muted-foreground">{L.groupMembers(p.members.length)}</span>
					</Label>
				</div>
			{/each}
		</div>
		{#if singles}
			<div class="flex items-start gap-2.5">
				<Checkbox id="group-replace" bind:checked={replace} aria-describedby="group-replace-hint" />
				<div class="grid gap-1">
					<Label for="group-replace" class="leading-snug font-normal">{L.replace(singles)}</Label>
					<p id="group-replace-hint" class="text-xs text-muted-foreground">{L.replaceHint}</p>
				</div>
			</div>
		{/if}
		<Dialog.Footer>
			<Button variant="outline" onclick={close}>{t.monitor.cancel}</Button>
			<Button
				disabled={grouping.busy || !chosen.length}
				onclick={async () => {
					await createGroups(chosen, replace);
					close();
				}}
			>
				{grouping.busy ? L.groupBusy : L.groupCreate(chosen.length)}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
