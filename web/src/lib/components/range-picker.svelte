<script lang="ts" generics="R extends keyof typeof t.detail.ranges">
	import { Button } from '#lib/components/ui/button/index.js';
	import { t } from '#lib/strings.js';

	let { ranges, value = $bindable() }: { ranges: R[]; value: R } = $props();
</script>

<div role="radiogroup" aria-label={t.detail.rangeLabel} class="flex gap-1 rounded-md border p-0.5">
	{#each ranges as r (r)}
		<Button
			size="sm"
			class="max-sm:px-1.5 max-[22rem]:text-xs"
			variant={value === r ? 'secondary' : 'ghost'}
			role="radio"
			aria-checked={value === r}
			onclick={() => (value = r)}
		>
			{t.detail.ranges[r]}
		</Button>
	{/each}
</div>
