<script lang="ts">
	import { Command as CommandPrimitive } from 'bits-ui';
	import { cn } from '#lib/utils.js';

	let {
		ref = $bindable(null),
		class: className,
		heading,
		children,
		...restProps
	}: CommandPrimitive.GroupProps & { heading: string } = $props();
</script>

<CommandPrimitive.Group
	bind:ref
	data-slot="command-group"
	class={cn('not-first:mt-2', className)}
	{...restProps}
>
	<CommandPrimitive.GroupHeading class="px-2.5 py-1.5 text-xs text-muted-foreground">
		{heading}
	</CommandPrimitive.GroupHeading>
	<CommandPrimitive.GroupItems>{@render children?.()}</CommandPrimitive.GroupItems>
</CommandPrimitive.Group>
