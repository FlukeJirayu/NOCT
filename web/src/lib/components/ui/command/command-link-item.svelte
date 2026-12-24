<script lang="ts">
	import { Command as CommandPrimitive } from 'bits-ui';
	import { cn } from '#lib/utils.js';

	let {
		ref = $bindable(null),
		class: className,
		...restProps
	}: CommandPrimitive.LinkItemProps = $props();
</script>

<!-- Reached with the arrow keys, so Tab goes past the list. -->
<CommandPrimitive.LinkItem
	bind:ref
	data-slot="command-link-item"
	tabindex={-1}
	class={cn(
		'flex min-h-11 cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-1.5 text-sm outline-none select-none data-selected:bg-accent data-selected:font-medium data-selected:text-accent-foreground [&_svg]:shrink-0',
		className
	)}
	{...restProps}
/>
