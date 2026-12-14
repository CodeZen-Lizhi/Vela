<script lang="ts">
  import * as Field from "$lib/components/ui/field";
  import { Input } from "$lib/components/ui/input";
  import type { Pricing } from "$lib/generated/mygo";
  import { money, rateNames, rateUnit, unitLabel } from "./display";
  import { pricingReady, primaryKeys } from "./pricing-ready";
  import { updateRate } from "./rate-edit";
  import RateFields from "./RateFields.svelte";

  /** 基础价格采用美元单价；未输入的常驻项不生成零价。其他维度沿用原有规则编辑器。 */
  let { pricing = $bindable(), kind, manual, requirePrices, multiplier = false }: {
    pricing: Pricing;
    kind: string;
    manual: boolean;
    requirePrices: boolean;
    /** 仅在主动切换且输入单价大于零时使用倍率。 */
    multiplier?: boolean;
  } = $props();

  /** 只为当前模型类型展示相关主价；其他已有计价维度始终可见。 */
  const prefix = $props.id();
  const keys = $derived(primaryKeys(kind));
  const ready = $derived(pricingReady(kind, pricing));

  /** 只有缓存价格可按基础输入价格换算。 */
  const input = $derived(pricing.base.find(rate => rate.key === "input")?.price ?? 0);
  const useRatio = $derived(multiplier && input > 0 && kind === "chat");

  /** 清空单价时移除对应维度，避免将未填写的值记作免费或保留旧金额。 */
  function changeRate(key: string, value: number): void {
    const rate = pricing.base.find(item => item.key === key);
    if (!Number.isFinite(value) || value < 0) {
      pricing.base = pricing.base.filter(item => item.key !== key);
    } else if (rate) {
      if (useRatio) updateRate(pricing.base, rate, value);
      else rate.price = value;
    } else {
      const price = useRatio && key.startsWith("cache_") ? value * input : value;
      pricing.base.push({ key, unit: rateUnit(key), price });
    }
  }
</script>

<Field.FieldGroup class="rate-fields">
  {#each keys as key (key)}
    {@const rate = pricing.base.find(item => item.key === key)}
    {@const ratio = useRatio && key.startsWith("cache_")}
    {@const required = requirePrices && (kind === "chat" ? !key.startsWith("cache_") : !ready)}
    <Field.Field class="rate-field min-w-0 gap-1.5">
      <Field.Label for={`${prefix}-${key}`} class="flex-wrap gap-x-1 gap-y-0">
        {key === "cache_write" ? "缓存写入" : rateNames[key]}{required ? " *" : ""}
        <span class="whitespace-nowrap text-muted-foreground">{ratio ? "倍率" : rateUnit(key) === "million_tokens" ? "$/M" : unitLabel(rateUnit(key))}</span>
      </Field.Label>
      <Input id={`${prefix}-${key}`} type="number" min="0" step="any" {required}
        placeholder={key.startsWith("cache_") ? "选填" : undefined}
        value={rate && ratio ? Number((rate.price / input).toPrecision(12)) : rate?.price} oninput={(event) => changeRate(key, event.currentTarget.valueAsNumber)} />
      {#if rate && ratio}<span class="text-xs text-muted-foreground">{money(rate.price)} / 百万 Token</span>{/if}
    </Field.Field>
  {/each}
</Field.FieldGroup>
<RateFields bind:rates={pricing.base} allowAdd={manual} {kind} exclude={keys} useRatio={useRatio} />
