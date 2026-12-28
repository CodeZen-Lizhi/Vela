<script lang="ts">
  import { ChevronDown } from "@lucide/svelte";
  import * as Collapsible from "$lib/components/ui/collapsible";
  import * as Field from "$lib/components/ui/field";
  import { Button } from "$lib/components/ui/button";
  import { Input } from "$lib/components/ui/input";
  import { Badge } from "$lib/components/ui/badge";
  import type { ProviderKeyQuery, ProviderKeyQueryDraft } from "$lib/generated/mygo";
  import Choice from "./Choice.svelte";
  import QueryConnection from "./QueryConnection.svelte";
  import { defaultKeyQuery } from "./query-defaults";

  /** 只维护上游同步草稿；读取、保存和 Key 生命周期仍由父级负责。 */
  let { draft = $bindable(defaultKeyQuery()), disabled = false, queryState = null, providerQueryMode = "" }: {
    /** 名称来源、倍率来源及当前 Key 的查询连接草稿。 */
    draft?: ProviderKeyQueryDraft;
    /** 父表单加载或保存时统一禁用字段。 */
    disabled?: boolean;
    /** 已保存配置的最近同步状态；新增 Key 尚未查询时为空。 */
    queryState?: ProviderKeyQuery | null;
    /** 跟随供应商连接时实际使用的默认查询方式。 */
    providerQueryMode?: string;
  } = $props();

  /** 当前 Key 有效查询方式：跟随默认连接用默认方式，独立覆盖为 Sub2API。 */
  const effectiveMode = $derived(draft.reuseProvider ? (providerQueryMode || "") : "sub2api");
  /** 仅 Sub2API 有效连接允许上游名称/自动倍率；自定义模式界面不显示上游选项。 */
  const canUpstream = $derived(effectiveMode === "sub2api");
  /** 高级独立覆盖折叠默认收起；已有独立连接时自动展开。 */
  let overrideOpen = $state(untrackInit());
  function untrackInit(): boolean { return !draft.reuseProvider; }

  // 默认连接为自定义 API（或未配置 Sub2API）时，跟随默认连接的草稿只保留手动来源；独立 Sub2API 覆盖不受影响。
  $effect(() => {
    if (!canUpstream && draft.reuseProvider) {
      if (draft.nameSource !== "manual") draft.nameSource = "manual";
      if (draft.multiplierSource !== "manual") draft.multiplierSource = "manual";
    }
  });
  const hasUpstreamSource = $derived(draft.nameSource !== "manual" || draft.multiplierSource !== "manual");
  /** 连接切为非 Sub2API 时，跟随默认连接的草稿不再保留上游来源显示；仅由保存后的后端降级落库。 */
  const statuses = $derived(queryState ? [
    { label: "名称", source: queryState.nameSource, status: queryState.nameStatus },
    { label: "倍率", source: queryState.multiplierSource, status: queryState.multiplierStatus },
  ].filter((entry) => entry.source !== "manual") : []);

  const nameOptions = $derived(canUpstream
    ? [{ value: "manual", label: "手动填写" }, { value: "upstream_key", label: "上游 Key 名称" }, { value: "upstream_group", label: "上游分组名称" }]
    : [{ value: "manual", label: "手动填写" }]);
  const multiplierOptions = $derived(canUpstream
    ? [{ value: "manual", label: "手动设置" }, { value: "upstream", label: "跟随上游" }]
    : [{ value: "manual", label: "手动设置" }]);

  /** 开启独立覆盖时默认给出 Sub2API 草稿并自动展开高级表单；切回跟随时保留草稿不丢。 */
  function setOwnership(mode: string): void {
    const enabled = mode === "independent";
    draft.reuseProvider = !enabled;
    if (enabled) draft.config = { ...draft.config, mode: "sub2api" };
  }
  const ownership = {
    get value(): string { return draft.reuseProvider ? "follow" : "independent"; },
    set value(next: string) { setOwnership(next); },
  };
</script>

<Field.Set {disabled} class="key-sync-fields">
  <Field.Field orientation="horizontal" class="provider-setting-row">
    <Field.Label>名称来源</Field.Label>
    <Field.Content>
      <Choice bind:value={draft.nameSource} label="Key 名称来源" {disabled} options={nameOptions} />
      <Field.Description>{canUpstream ? "名称与倍率来源独立；查询失败时保留当前名称。" : "当前默认连接为自定义 API（或尚未配置 Sub2API），仅支持手动维护名称。"}</Field.Description>
    </Field.Content>
  </Field.Field>

  <Field.Field orientation="horizontal" class="provider-setting-row">
    <Field.Label>倍率来源</Field.Label>
    <Field.Content>
      <Choice bind:value={draft.multiplierSource} label="Key 倍率来源" {disabled} options={multiplierOptions} />
      <Field.Description>{canUpstream ? "跟随上游时自动补查倍率；切回手动保留当前数值。" : "自定义 API 不支持查询倍率，请手动设置。"}</Field.Description>
    </Field.Content>
  </Field.Field>

  {#if !canUpstream && hasUpstreamSource && !draft.reuseProvider}
    <Field.Description>独立连接配置仅支持 Sub2API，请填写下方站点地址与 Refresh Token。</Field.Description>
  {/if}

  <div class="key-sync-divider" aria-hidden="true"></div>
  <Field.Field orientation="horizontal" class="provider-setting-row">
    <Field.Label>查询连接归属</Field.Label>
    <Field.Content>
      <p class="text-xs text-muted-foreground">{draft.reuseProvider ? "跟随供应商「账户与同步」默认连接，复用站点与认证。" : "使用独立 Sub2API 连接（不随供应商默认连接改动）。"}</p>
    </Field.Content>
  </Field.Field>

  <Collapsible.Root bind:open={overrideOpen} class="override-collapsible rounded-[10px] border">
    <Collapsible.Trigger {disabled}>{#snippet child({ props })}
      <Button {...props} variant="ghost" size="disclosure" class="w-full">
        <span>高级：独立查询连接</span>
        <span class="override-summary">{draft.reuseProvider ? "跟随供应商连接" : "使用独立连接"}</span>
        <ChevronDown class={overrideOpen ? "size-4 rotate-180" : "size-4"} />
      </Button>
    {/snippet}</Collapsible.Trigger>
    <Collapsible.Content forceMount class="override-content">
      <Field.Field orientation="horizontal" class="provider-setting-row">
        <Field.Label>独立连接开关</Field.Label>
        <Field.Content>
          <Choice bind:value={ownership.value} label="Key 连接归属" {disabled} options={[{ value: "follow", label: "跟随供应商连接" }, { value: "independent", label: "使用独立连接" }]} />
          <Field.Description>{draft.reuseProvider ? "展开并选择「使用独立连接」可为本 Key 单独指定 Sub2API 站点。" : "独立配置只作用于当前 Key，不会提升到供应商，也不受供应商默认连接切换影响。"}</Field.Description>
        </Field.Content>
      </Field.Field>
      {#if !draft.reuseProvider}
        <QueryConnection bind:value={draft.config} forKey />
      {/if}
    </Collapsible.Content>
  </Collapsible.Root>

  {#if statuses.length}
    <section class="query-status" aria-label="已保存配置的最近同步状态">
      <header class="query-status-heading"><div><h3>最近同步</h3><p>以下结果来自已保存配置；来源或连接修改将在保存后生效。</p></div>{#if queryState?.groupName}<Badge variant="neutral">分组 · {queryState.groupName}</Badge>{/if}</header>
      <div class="query-status-list">{#each statuses as entry}{@const lastSuccess=entry.status.lastSuccess && !entry.status.lastSuccess.startsWith("0001-")}<div class="query-status-row"><div class="query-status-copy"><strong>{entry.label}</strong><small>{lastSuccess ? `最后成功：${new Date(entry.status.lastSuccess).toLocaleString()}` : "尚未成功同步"}</small></div><Badge variant={entry.status.state === "success" ? "positive" : entry.status.state === "failed" ? "negative" : "neutral"}>{entry.status.state === "success" ? "同步成功" : entry.status.state === "failed" ? "同步失败" : "尚未同步"}</Badge>{#if entry.status.error}<p>{entry.status.error}</p>{:else if entry.status.state === "failed"}<p>{lastSuccess ? "当前值不是本次查询结果，已保留上次成功值。" : "当前值不代表上游同步结果。"}</p>{/if}</div>{/each}</div>
    </section>
  {/if}
</Field.Set>

<style>
  :global(.key-sync-fields) { gap: 16px; }
  .key-sync-divider { height: 1px; background: var(--border); }
  :global(.override-collapsible) { border: 1px solid var(--border); border-radius: 10px; overflow: hidden; }
  :global(.override-collapsible [data-slot="collapsible-trigger"]) { width: 100%; justify-content: space-between; padding-inline: 14px; }
  .override-summary { margin-left: auto; color: var(--muted-foreground); font-weight: 400; font-size: 11px; }
  :global(.override-content) { padding: 12px 14px; display: flex; flex-direction: column; gap: 14px; }
  .query-status { padding: 15px; border: 1px solid var(--border); border-radius: 10px; min-width: 0; }
  .query-status-heading { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
  .query-status-list { margin-top: 12px; border-top: 1px solid var(--border); }
  .query-status-row { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 4px 12px; padding-top: 11px; border-top: 1px solid var(--border); }
  .query-status-row:first-child { border-top: 0; }
  .query-status-copy { display: flex; min-width: 0; flex-direction: column; gap: 3px; }
  .query-status-copy strong { font-size: 12px; font-weight: 500; }
  .query-status-copy small, .query-status-row p { color: var(--muted-foreground); font-size: 11px; line-height: 1.55; overflow-wrap: anywhere; }
  .query-status-row p { grid-column: 1 / -1; color: var(--destructive); }
</style>
