<script lang="ts">
  import { Button } from "$lib/components/ui/button";
  import { Input } from "$lib/components/ui/input";
  import * as Select from "$lib/components/ui/select";
  import { Trash2 } from "@lucide/svelte";
  import * as Field from "$lib/components/ui/field";
  import type { Rate } from "$lib/generated/mygo";
  import { rateNames, unitLabel, newRate, money } from "./display";
  import { cacheMultiplier, updateRate } from "./rate-edit";

  /** 同档价格横向编辑；可换算缓存显示倍率，零或未知输入价时保留单价。手动模型允许补充维度。 */
  let { rates = $bindable<Rate[]>([]), readOnly = false, allowAdd = false, kind = "chat", exclude = [], useRatio = true }:
    { rates: Rate[]; readOnly?: boolean; allowAdd?: boolean; kind?: string; /** 由常驻单价字段管理的维度。 */ exclude?: string[]; /** 基础价格单价模式下同步使用单价。 */ useRatio?: boolean } = $props();
  /** 实例表单标识与待添加维度，不改变已存在价格项的身份。 */
  const prefix = $props.id();
  let addition = $state("");
  /** 按模型类型限制新增维度；已有数据始终保留显示。 */
  const available = $derived(Object.entries(rateNames).filter(([key]) =>
    !exclude.includes(key) && !rates.some((rate) => rate.key === key) &&
    (kind === "image" ? ["input", "image_input", "image_output", "per_image"].includes(key)
      : kind === "video" ? ["input", "per_second"].includes(key)
      : kind === "vector" ? ["input", "per_request"].includes(key)
      : !["per_image", "per_second"].includes(key))));
</script>

{#if rates.some(rate => !exclude.includes(rate.key))}
<Field.FieldGroup class="rate-fields">
  {#each rates as rate, i (rate.key)}
    {#if !exclude.includes(rate.key)}
    {@const multiplier = useRatio ? cacheMultiplier(rate, rates) : null}
    <Field.Field class="rate-field min-w-0 gap-1.5">
      <Field.Label for={`${prefix}-price-${i}`} class="flex-wrap gap-x-1 gap-y-0">
        <span class="whitespace-nowrap">{rate.key === "cache_write" ? rates.some((item) => item.key.startsWith("cache_write_")) ? "缓存创建·5分钟" : "缓存创建" : rate.key === "cache_write_1h" ? "缓存创建·1小时" : rateNames[rate.key] ?? rate.key}</span>
        <span class="whitespace-nowrap text-muted-foreground">{multiplier !== null ? "倍率" : rate.unit === "million_tokens" ? "$/M" : unitLabel(rate.unit)}</span>
      </Field.Label>
      <div class="flex items-center gap-1">
        <Input id={`${prefix}-price-${i}`} type="number" min="0" step="any" required
          value={multiplier === null ? rate.price : Number(multiplier.toPrecision(12))} readonly={readOnly}
          oninput={(event) => {
            const value = event.currentTarget.valueAsNumber;
            if (!Number.isFinite(value) || value < 0) return;
            if (useRatio) updateRate(rates, rate, value);
            else rate.price = value;
          }} />
        {#if allowAdd && !readOnly}<Button variant="ghost" size="icon-xs" aria-label={`移除${rateNames[rate.key]}价格`}
          onclick={() => (rates = rates.filter((_, n) => n !== i))}><Trash2 /></Button>{/if}
      </div>
      {#if multiplier !== null}<span class="text-xs text-muted-foreground">{money(rate.price)} / 百万 Token</span>{/if}
    </Field.Field>
    {/if}
  {/each}
</Field.FieldGroup>
{/if}
{#if !exclude.length && rates.length === 0}<p class="text-xs text-muted-foreground">未提供价格，保持未知</p>{/if}
{#if useRatio && rates.some((rate) => !exclude.includes(rate.key) && cacheMultiplier(rate, rates) !== null)}<p class="mt-2 text-xs text-muted-foreground">缓存倍率以当前档输入单价为基准</p>{/if}
{#if allowAdd && !readOnly && available.length}
  <div class="mt-3 flex flex-wrap items-center gap-2">
    <Select.Root type="single" bind:value={addition}><Select.Trigger aria-label="新增价格维度">{rateNames[addition] ?? "选择价格项"}</Select.Trigger><Select.Content><Select.Group>
      {#each available as [value, label]}<Select.Item {value}>{label}</Select.Item>{/each}
    </Select.Group></Select.Content></Select.Root>
    <Button variant="outline" size="sm" disabled={!available.some(([key]) => key === addition)} onclick={() => {rates = [...rates, newRate(addition)]; addition = "";}}>添加价格项</Button>
  </div>
{/if}

<style>
  /* 按价格组实际宽度排列短数值，避免视口断点让足够宽的弹窗提前换行。 */
  /* 同排字段共用标签、输入及说明的行高，长标签换行时输入框仍对齐。 */
  :global(.rate-fields > .rate-field) { display: grid; grid-template-rows: subgrid; grid-row: span 3; align-self: stretch; align-items: start; }
  :global(.rate-fields) { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 128px), 1fr)); gap: 8px; align-items: start; }
</style>
