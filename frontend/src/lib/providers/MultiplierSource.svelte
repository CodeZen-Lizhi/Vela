<script lang="ts">
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import { Hint } from "$lib/components/ui/tooltip";

  /** 倍率来源分段选择；自定义 API 默认连接下隐藏自动选项。 */
  let { value, disabled = false, label = "倍率来源", disableUpstream = false, upstreamHint = "当前连接为自定义 API，不支持自动同步倍率", onchange }: {
    /** manual 为手动维护，upstream 为跟随上游。 */
    value: string;
    /** 读取或保存期间禁止重复操作。 */
    disabled?: boolean;
    /** 多把 Key 同屏时标明控件所属对象。 */
    label?: string;
    /** 自定义 API 或不可用连接时禁止选择自动倍率。 */
    disableUpstream?: boolean;
    /** 禁用自动倍率时的悬停说明。 */
    upstreamHint?: string;
    /** 点击未选中的来源时交由父级更新。 */
    onchange: (value: "manual" | "upstream") => void;
  } = $props();
</script>

<ToggleGroup.Root type="single" {value} {disabled} variant="segmented" size="xs" spacing={1} aria-label={label}
  onValueChange={(next) => { if (next === "manual" || (next === "upstream" && !disableUpstream)) onchange(next); }}>
  <ToggleGroup.Item value="manual">手动</ToggleGroup.Item>
  {#if !disableUpstream}
    <ToggleGroup.Item value="upstream">自动</ToggleGroup.Item>
  {:else}
    <Hint text={upstreamHint}>{#snippet children(props)}<span {...props}><ToggleGroup.Item value="upstream" disabled>自动</ToggleGroup.Item></span>{/snippet}</Hint>
  {/if}
</ToggleGroup.Root>
