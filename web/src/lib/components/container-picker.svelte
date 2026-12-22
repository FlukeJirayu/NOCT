<script lang="ts">
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { groupByProject } from '#lib/containers.js';
	import { t } from '#lib/strings.js';

	type Props = { selected: string[]; invalid?: boolean; describedby?: string };
	let { selected = $bindable(), invalid = false, describedby }: Props = $props();
	const L = t.containers;
	let known = $state<components['schemas']['Container'][]>([]);
	let q = $state('');
	// Empty when Docker is off or unreachable; names can still be typed.
	$effect(() => {
		void api.GET('/containers').then(({ data }) => {
			known = data?.items ?? [];
		});
	});

	const typed = $derived(q.trim());
	// Selected names Docker does not list (removed, or Docker unreachable) stay visible, so
	// they can be unticked.
	const all = $derived([
		...known.map(({ name, project }) => ({ name, project })),
		...selected
			.filter((n) => !known.some((c) => c.name === n))
			.map((name) => ({ name, project: '' }))
	]);
	const groups = $derived(
		groupByProject(
			all.filter((c) => (c.name + ' ' + c.project).toLowerCase().includes(typed.toLowerCase()))
		).map((g) => {
			const names = g.items.map((c) => c.name);
			return {
				project: g.project,
				names,
				picked: names.filter((n) => selected.includes(n)).length
			};
		})
	);
	const canAdd = $derived(
		/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$/.test(typed) && !all.some((c) => c.name === typed)
	);

	function set(names: string[], on: boolean) {
		const rest = selected.filter((n) => !names.includes(n));
		selected = on ? [...rest, ...names] : rest;
	}
	function add() {
		if (!canAdd) return;
		set([typed], true);
		q = '';
	}
</script>

<div class="grid gap-2">
	<div class="flex gap-2">
		<Input
			id="containers"
			type="search"
			bind:value={q}
			autocomplete="off"
			placeholder={L.searchPick}
			aria-invalid={invalid}
			aria-describedby={describedby}
			onkeydown={(e: KeyboardEvent) => {
				if (e.key !== 'Enter') return;
				e.preventDefault(); // Enter here must not submit the form
				add();
			}}
		/>
		{#if canAdd}<Button variant="outline" onclick={add}>{L.addTyped(typed)}</Button>{/if}
	</div>
	{#if groups.length}
		<div class="max-h-72 overflow-y-auto rounded-md border">
			{#each groups as g (g.project)}
				<div class="border-b p-2 last:border-b-0">
					{#if g.project}
						<label class="flex min-h-7 items-center gap-2 text-sm font-medium">
							<Checkbox
								checked={g.picked === g.names.length}
								indeterminate={g.picked > 0 && g.picked < g.names.length}
								onCheckedChange={(on: boolean) => set(g.names, on)}
								aria-label={L.selectGroup(g.project)}
							/>
							{g.project}
						</label>
					{:else if groups.length > 1}
						<p class="min-h-7 text-sm font-medium text-muted-foreground">{L.noProject}</p>
					{/if}
					{#each g.names as name (name)}
						<label
							class="flex min-h-7 items-center gap-2 font-mono text-sm {g.project ? 'pl-6' : ''}"
						>
							<Checkbox
								checked={selected.includes(name)}
								onCheckedChange={(on: boolean) => set([name], on)}
								aria-label={name}
							/>
							<span class="break-all">{name}</span>
						</label>
					{/each}
				</div>
			{/each}
		</div>
	{/if}
	<p class="text-sm text-muted-foreground" aria-live="polite">{L.selected(selected.length)}</p>
</div>
