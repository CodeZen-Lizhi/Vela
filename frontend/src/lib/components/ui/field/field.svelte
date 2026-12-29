<script lang="ts" module>
	import { tv, type VariantProps } from "tailwind-variants";

	/** 表单控件占满可用宽度，读屏专用标签保持一像素的隐藏区域。 */
	export const fieldVariants = tv({
		base: "data-[invalid=true]:text-destructive gap-3 group/field flex w-full",
		variants: {
			orientation: {
				vertical: "flex-col [&>:not(.sr-only)]:w-full [&>.sr-only]:w-px",
				horizontal:
					"flex-row items-center has-[>[data-slot=field-content]]:items-start *:data-[slot=field-label]:flex-auto has-[>[data-slot=field-content]]:[&>[role=checkbox],[role=radio]]:mt-px",
				responsive:
					"flex-col [&>:not(.sr-only)]:w-full @md/field-group:flex-row @md/field-group:items-center @md/field-group:[&>:not(.sr-only)]:w-auto @md/field-group:has-[>[data-slot=field-content]]:items-start @md/field-group:*:data-[slot=field-label]:flex-auto [&>.sr-only]:w-px @md/field-group:has-[>[data-slot=field-content]]:[&>[role=checkbox],[role=radio]]:mt-px",
			},
		},
		defaultVariants: {
			orientation: "vertical",
		},
	});

	export type FieldOrientation = VariantProps<typeof fieldVariants>["orientation"];
</script>

<script lang="ts">
	import { cn, type WithElementRef } from "$lib/utils.js";
	import type { HTMLAttributes } from "svelte/elements";

	let {
		ref = $bindable(null),
		class: className,
		orientation = "vertical",
		children,
		...restProps
	}: WithElementRef<HTMLAttributes<HTMLDivElement>> & {
		orientation?: FieldOrientation;
	} = $props();
</script>

<div
	bind:this={ref}
	role="group"
	data-slot="field"
	data-orientation={orientation}
	class={cn(fieldVariants({ orientation }), className)}
	{...restProps}
>
	{@render children?.()}
</div>
