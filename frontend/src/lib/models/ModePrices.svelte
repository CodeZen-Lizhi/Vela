<script lang="ts">
  import type { Pricing, Rate } from "$lib/generated/mygo";
  import { money, rateNames, unitLabel } from "./display";

  /** 倍率模式的只读价格明细；按当前 Standard 草稿派生，不写回显式价格。 */
  let { pricing, multiplier }: {
    /** Standard 的基础价格与上下文阶梯，缺失维度保持未知。 */
    pricing: Pricing;
    /** 当前模式倍率；清空或无效时不显示计算结果。 */
    multiplier: number | null;
  } = $props();
  /** 有效倍率才能形成预览；输入过程中的空值不能当作零价。 */
  const valid = $derived(multiplier !== null && Number.isFinite(multiplier) && multiplier > 0);

  /** 上下文边界沿用详情中的 K/M Token 表示。 */
  function tokens(value: number): string {
    return value >= 1_000_000
      ? `${Number((value / 1_000_000).toFixed(2))}M`
      : value >= 1000
        ? `${Number((value / 1000).toFixed(2))}K`
        : String(value);
  }
</script>

{#snippet rates(items: Rate[], factor: number)}
  <dl class="mode-rates">
    {#each items as rate}
      <div>
        <dt>{rateNames[rate.key] ?? rate.key}</dt>
        <dd>{money(rate.price * factor)}</dd>
        <small>{unitLabel(rate.unit)}</small>
      </div>
    {/each}
  </dl>
  {#if !items.length}<p class="mode-note">未提供价格，保持未知</p>{/if}
{/snippet}

<div class="mode-prices">
  {#if valid && multiplier !== null}
    {#if pricing.tiers.length}
      <p class="mode-range">≤ {tokens(pricing.tiers[0]!.above)} Token</p>
    {/if}
    {@render rates(pricing.base, multiplier)}
    {#each pricing.tiers as tier, index}
      <p class="mode-range">
        &gt; {tokens(tier.above)}{#if pricing.tiers[index + 1]} 且 ≤ {tokens(pricing.tiers[index + 1]!.above)}{/if} Token
      </p>
      {@render rates(tier.rates, multiplier)}
    {/each}
  {:else}
    <p class="mode-note">填写有效倍率后展示价格</p>
  {/if}
</div>

<style>
  .mode-rates {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(130px, 1fr));
  }
  .mode-rates > div { padding: 13px 16px; min-width: 0; }
  .mode-rates dt, .mode-range, .mode-note {
    color: var(--muted-foreground);
    font-size: 11px;
    line-height: 1.6;
  }
  .mode-rates dd {
    font-size: 15px;
    font-weight: 600;
    margin: 5px 0 2px;
    font-variant-numeric: tabular-nums;
  }
  .mode-rates small { color: var(--muted-foreground); font-size: 10px; }
  .mode-range { padding: 10px 14px 0; }
  .mode-note { padding: 14px 16px; }
  @media (max-width: 1100px) {
    .mode-rates { grid-template-columns: repeat(3, minmax(0, 1fr)); }
  }
</style>
