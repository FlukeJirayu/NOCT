<script lang="ts">
	import { Command as CommandPrimitive } from 'bits-ui';
	import { cn } from '#lib/utils.js';

	let {
		ref = $bindable(null),
		value = $bindable(''),
		class: className,
		'aria-controls': controls,
		...restProps
	}: CommandPrimitive.InputProps = $props();
</script>

<!-- bits-ui names no listbox by itself. text-base: iOS zooms in on a smaller input. -->
<CommandPrimitive.Input bind:ref bind:value {...restProps}>
	{#snippet child({ props })}
		<input
			{...props}
			bind:value
			data-slot="command-input"
			aria-controls={controls}
			class={cn(
				'h-12 w-full min-w-0 bg-transparent text-base outline-none placeholder:text-muted-foreground',
				className
			)}
		/>
	{/snippet}
</CommandPrimitive.Input>
