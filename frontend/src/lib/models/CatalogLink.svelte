<script lang="ts">
  import { VelaService, type CatalogEntry, type Model, type Rate, type Tier } from "$lib/generated/mygo";
  import * as Dialog from "$lib/components/ui/dialog";
  import * as Table from "$lib/components/ui/table";
  import * as RadioGroup from "$lib/components/ui/radio-group";
  import { Label } from "$lib/components/ui/label";
  import { Button } from "$lib/components/ui/button";
  import { modeLabel, money, rateNames, unitLabel } from "./display";
  import ModelCapabilities from "./ModelCapabilities.svelte";

  /** 对比打开时的模型和候选快照，服务端核对两者仍然有效后再写入。 */
  let { model, entry, onclose, ondone }: {
    model: Model;
    entry: CatalogEntry;
    onclose: () => void;
    ondone: (updated: Model, ignored: boolean) => void;
  } = $props();

  /** 默认保留本地价格，只有用户主动选择才整套覆盖。 */
  let choice = $state("keep");
  let busy = $state(false);
  let error = $state("");

  /** 小额价格保留原始精度，避免实际差异被两位小数抹掉。 */
  function price(value: number): string {
    return Number(value.toFixed(2)) === value ? money(value) : `$${value}`;
  }

  /** 按计价维度对齐，两侧即使顺序不同也能逐项查看差异。 */
  function comparison(item: Model | CatalogEntry, vendor: string): Map<string, string> {
    const rows = new Map([
      ["显示名称", item.name],
      ["模型 ID", item.modelId],
      ["厂商", vendor],
      ["上下文", item.context ? `${item.context.toLocaleString()} Token` : "未知"],
    ]);
    const pricing = item.pricing;
    /** 阶梯阈值与模式保留在行名中，避免相同基础维度互相覆盖。 */
    function rates(values: Rate[], prefix: string) {
      for (const rate of values) {
        rows.set(`${prefix}${rateNames[rate.key] ?? rate.key} · ${unitLabel(rate.unit)}`, price(rate.price));
      }
    }
    /** 阈值为严格大于的输入 Token 数。 */
    function tiers(values: Tier[], prefix: string) {
      for (const tier of values) rates(tier.rates, `${prefix}> ${tier.above} Token · `);
    }
    rates(pricing.base, "");
    tiers(pricing.tiers, "");
    for (const mode of pricing.modes) {
      const name = modeLabel(mode.name);
      if (mode.multiplier !== null) rows.set(name, `${mode.multiplier}×`);
      rates(mode.rates, `${name} · `);
      tiers(mode.tiers, `${name} · `);
    }
    if (pricing.schedules.length) rows.set("分时基准", pricing.baseline || "基础价格");
    for (const window of pricing.schedules) {
      const days = window.days.map((day) => "日一二三四五六"[day]).join("、");
      const excluded = window.excludedDates.length ? `（排除 ${window.excludedDates.join("、")}）` : "";
      rows.set(`${window.timezone} 周${days} ${window.start}–${window.end}${excluded}`, `${window.multiplier}×`);
    }
    for (const image of pricing.images) {
      const size = image.size || `${image.minPixels}–${image.maxPixels || "不限"} px`;
      rows.set(`${size} ${image.quality} · 美元 / 张`, price(image.price));
    }
    for (const video of pricing.videos) rows.set(`${video.resolution} · 美元 / 秒`, price(video.price));
    return rows;
  }

  /** 每行都显示本地和目录两侧，包括仅本地有值、替换后会丢失的价格。 */
  const local = $derived(comparison(model, model.manufacturerName || "未指定"));
  const remote = $derived(comparison(entry, entry.providerName));
  const labels = $derived([...new Set([...local.keys(), ...remote.keys()])]);

  /** 忽略仅隐藏列表提示，仍可从详情重新打开确认。 */
  async function save(action: string): Promise<void> {
    if (busy) return;
    busy = true;
    error = "";
    try {
      const updated = await VelaService.linkModel(model.id, model.revision, entry, action);
      ondone(updated, action === "ignore");
    } catch (cause) {
      error = cause instanceof Error ? cause.message : String(cause);
    } finally {
      busy = false;
    }
  }
</script>

<Dialog.Root open onOpenChange={(open) => { if (!open && !busy) onclose(); }}>
  <Dialog.Content class="min-w-0 gap-4 sm:max-w-[min(42rem,calc(100vw-3rem))]" showCloseButton={!busy}>
    <Dialog.Header>
      <Dialog.Title>关联在线目录</Dialog.Title>
      <Dialog.Description>关联后参与价格同步并补充缺失资料。保留本地名称、供应商关联和历史费用。</Dialog.Description>
    </Dialog.Header>
    <div class="min-w-0 max-h-[49dvh] overflow-auto rounded-lg border">
      <Table.Root class="table-fixed">
        <Table.Header>
          <Table.Row>
            <Table.Head>配置项</Table.Head>
            <Table.Head>当前配置</Table.Head>
            <Table.Head>在线目录</Table.Head>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {#each labels as label}
            <Table.Row>
              <Table.Cell class="py-2 whitespace-normal wrap-anywhere">{label}</Table.Cell>
              <Table.Cell class="py-2 whitespace-normal wrap-anywhere tabular-nums">{local.get(label) ?? "—"}</Table.Cell>
              <Table.Cell class="py-2 whitespace-normal wrap-anywhere tabular-nums">
                <span class:text-primary={remote.get(label) !== local.get(label)}>{remote.get(label) ?? "—"}</span>
              </Table.Cell>
            </Table.Row>
          {/each}
          {#if model.capabilities.length || entry.capabilities.length}
            <Table.Row>
              <Table.Cell>模型能力</Table.Cell>
              {#each [model, entry] as item}
                <Table.Cell>{#if item.capabilities.length}<ModelCapabilities values={item.capabilities} />{:else}未知{/if}</Table.Cell>
              {/each}
            </Table.Row>
          {/if}
        </Table.Body>
      </Table.Root>
    </div>
    {#each entry.warnings ?? [] as warning}<p class="text-caution">{warning}</p>{/each}
    <RadioGroup.Root bind:value={choice} disabled={busy} aria-label="价格处理方式">
      <div class="flex items-center gap-2">
        <RadioGroup.Item value="keep" id="link-keep" />
        <Label for="link-keep">保留本地价格，补充缺失的基础单价和未配置的规则组</Label>
      </div>
      <div class="flex items-center gap-2">
        <RadioGroup.Item value="replace" id="link-replace" />
        <Label for="link-replace">使用在线目录价格，替换全部本地价格规则</Label>
      </div>
    </RadioGroup.Root>
    {#if error}<p role="alert" class="text-destructive">{error}</p>{/if}
    <Dialog.Footer>
      {#if !model.matchIgnored}
        <Button class="sm:mr-auto" variant="ghost" disabled={busy} onclick={() => save("ignore")}>忽略此匹配</Button>
      {/if}
      <Button variant="outline" disabled={busy} onclick={onclose}>取消</Button>
      <Button disabled={busy} onclick={() => save(choice)}>确认关联</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
