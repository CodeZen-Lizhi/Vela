<script lang="ts">
  import { Zap } from "@lucide/svelte";
  import { Badge } from "$lib/components/ui/badge";

  /** 请求档位保留协议原值，仅将 priority 与 fast 统一展示为闪电 Fast 标识。 */
  let { tier }: {
    /** 原始请求档位；空值及 standard 不显示。 */
    tier: string;
  } = $props();
  const fast = $derived(tier === "priority" || tier === "fast");
</script>

{#if tier && tier.toLowerCase() !== "standard"}
  <Badge variant="parameter" title={tier}>
    {#if fast}<Zap aria-hidden="true" />{/if}{fast ? "Fast" : tier}
  </Badge>
{/if}
