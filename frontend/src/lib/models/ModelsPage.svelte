<script lang="ts">
  import * as Alert from "$lib/components/ui/alert";
  import { Hint } from "$lib/components/ui/tooltip";
  import { onMount, tick } from "svelte";
  import { isMyGo } from "mygo-runtime";
  import {
    Plus,
    RefreshCw,
    Search,
    Eye,
    Pencil,
    Trash2,
    Box,
    Copy,
    Check,
    ArrowLeft,
  } from "@lucide/svelte";
  import PageHeader from "$lib/components/PageHeader.svelte";
  import { Button } from "$lib/components/ui/button";
  import * as Select from "$lib/components/ui/select";
  import * as InputGroup from "$lib/components/ui/input-group";
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import ModelBrand from "./ModelBrand.svelte";
  import CatalogLink from "./CatalogLink.svelte";
  import { pricingReady } from "./pricing-ready";
  import ModelCapabilities from "./ModelCapabilities.svelte";
  import PriceSummary from "./PriceSummary.svelte";
  import ModelDetails from "./ModelDetails.svelte";
  import * as Dialog from "$lib/components/ui/dialog";
  import * as Table from "$lib/components/ui/table";
  import ModelCatalog from "./ModelCatalog.svelte";
  import ModelEditor from "./ModelEditor.svelte";
  import {
    events,
    VelaService,
    type Model,
    type CatalogEntry,
    type Pricing,
  } from "$lib/generated/mygo";
  import { kinds, dateLabel, modelInitial, tokens } from "./display";
  /** 手动同步结果复用应用外壳的通知，后台检查不弹通知。 */
  let { notify }: { notify: (message: string) => void } = $props();
  /** 点击关联时冻结待比较的模型和来源快照，由服务端校验版本。 */
  let linking = $state<Model | null>(null);
  let models = $state<Model[]>([]),
    catalog = $state<CatalogEntry[]>([]);
  /** 根据精确来源区分同名目录项。 */
  const added = $derived(new Set(models.map((model) => model.sourceKey).filter(Boolean)));
  let query = $state(""),
    kind = $state("");
  let loading = $state(true),
    busy = $state(false),
    catalogLoading = $state(false),
    error = $state("");
  /** 目录状态只读轮询；代次用于刷新目录，价格内容比较用于识别来源更新，不覆盖任何编辑草稿。 */
  let catalogStatus = $state<Awaited<ReturnType<typeof VelaService.modelCatalogStatus>> | null>(null);
  /** 防止轮询重叠，并在组件卸载后忽略未完成的读取结果。 */
  let polling = false;
  let disposed = false;
  /** 本地读取失败独立展示，成功轮询后清除，不覆盖用户操作错误。 */
  let pollError = $state("");
  /** 目录下载错误与手动草稿独立，避免异步失败干扰填写。 */
  let catalogError = $state("");
  /** 表单打开时的有效价格快照，服务端据此按组识别本次用户修改。 */
  let originalPricing = $state<Pricing | undefined>();
  let createOriginalPricing = $state<Pricing | undefined>();
  /** 编辑会话初始来源价格，用于恢复后仍未改价时采用最新来源。 */
  let originalSourcePricing = $state<Pricing | undefined>();
  /** 来源在本次表单会话中已更新；提示与错误独立，不阻止提交。 */
  let sourceUpdated = $state(false);
  let createSourceUpdated = $state(false);
  let restoredGroups = $state<string[]>([]);
  /** 创建草稿只在最终提交时落库；来源条目用于保持精确来源身份。 */
  let createDraft = $state<Model | null>(null);
  let createEntry = $state<CatalogEntry | null>(null);
  /** 在线目录始终挂载，返回时用于恢复搜索焦点且不改变卡片滚动位置。 */
  let catalogPanel = $state<HTMLDivElement | null>(null);
  /** 最近成功复制的模型记录，用于按钮的轻量成功反馈。 */
  let copiedModelId = $state("");
  let addOpen = $state(false),
    editorOpen = $state(false),
    deleteOpen = $state(false);
  let selected = $state<Model | null>(null),
    draft = $state<Model | null>(null),
    readOnly = $state(false),
    dialogError = $state("");
  const filtered = $derived(
    models.filter(
      (m) =>
        (!kind || kind === "all" || m.kind === kind) &&
        `${m.name} ${m.modelId} ${m.family} ${m.providerName} ${m.manufacturerName ?? ""} ${m.capabilities.map((c) => capabilityLabel(c)).join(" ")}`
          .toLowerCase()
          .includes(query.toLowerCase()),
    ),
  );

  /** 统一错误显示，保留失败时的列表和表单草稿。 */
  function message(e: unknown): string {
    return e instanceof Error ? e.message : String(e);
  }
  /** 加载真实 Go 数据；浏览器预览保持空白并明确说明能力范围。 */
  async function load(): Promise<void> {
    loading = true;
    error = "";
    try {
      if (!isMyGo()) return;
      models = await VelaService.listModels();
    } catch (e) {
      error = message(e);
    } finally {
      loading = false;
    }
  }
  /** 手动添加沿用搜索词，目录继续挂载以保留筛选和滚动位置。 */
  function openManual(id = ""): void {
    selectForCreate(null, id);
  }
  /** 仅资料齐全的候选可以直接保存，缺价时交给用户补充或明确跳过。 */
  async function quickAdd(entry: CatalogEntry): Promise<void> {
    if (busy) return;
    if (!entry.name.trim() || !entry.modelId || !pricingReady(entry.kind, entry.pricing)) {
      selectForCreate(entry);
      return;
    }
    busy = true;
    dialogError = "";
    try {
      const saved = await VelaService.addModel(entry.providerId, entry.modelId);
      models = [saved, ...models.filter((model) => model.id !== saved.id)];
      notify(`已添加 ${saved.name}`);
    } catch (e) {
      dialogError = message(e);
    } finally {
      busy = false;
    }
  }
  /** 每次打开都读取本地目录缓存，已存在候选不等待后台联网检查。 */
  async function openCatalog(): Promise<void> {
    createDraft = null;
    createEntry = null;
    addOpen = true;
    dialogError = "";
    catalogError = "";
    catalogLoading = true;
    try {
      catalog = await VelaService.modelCatalog();
    } catch (e) {
      catalogError = message(e);
    } finally {
      catalogLoading = false;
    }
  }
  /** 仅构造独立创建草稿，取消不写入；entry 为空表示手动创建。 */
  function selectForCreate(entry: CatalogEntry | null, id = ""): void {
    createEntry = entry;
    createSourceUpdated = false;
    dialogError = "";
    const pricing: Pricing = {base: [], tiers: [], modes: [], schedules: [], baseline: "", images: [], videos: []};
    createDraft = {id: "", revision: 0, editRevision: 0, modelId: entry?.canonicalId.split("/").slice(1).join("/") || entry?.modelId || id, name: entry?.name ?? "", family: entry?.family ?? "", kind: entry?.kind ?? "chat", context: entry?.context ?? 0, capabilities: [...(entry?.capabilities ?? [])], providerId: entry?.providerId ?? "", providerName: entry?.providerName ?? "手动创建", sourceModelId: entry?.modelId ?? "", canonicalId: entry?.canonicalId ?? "", official: entry?.official ?? false, sourceAvailable: !!entry, source: entry ? "basellm" : "", sourceKey: entry?.sourceKey ?? "", warnings: [...(entry?.warnings ?? [])], syncedAt: "", pricing: entry ? structuredClone($state.snapshot(entry.pricing)) : pricing, sourcePricing: entry ? structuredClone($state.snapshot(entry.pricing)) : pricing, overrides: []};
    createOriginalPricing = entry ? structuredClone($state.snapshot(entry.pricing)) : structuredClone(pricing);
  }
  /** 返回目录丢弃未提交草稿，保留目录筛选和滚动位置；焦点回到搜索框。 */
  async function returnToCatalog(): Promise<void> {
    createDraft = null;
    createEntry = null;
    dialogError = "";
    await tick();
    catalogPanel?.querySelector<HTMLInputElement>("input")?.focus({ preventScroll: true });
  }
  /** 最终创建一次提交名称与本地价格，失败保留草稿。 */
  async function add(event: SubmitEvent, skipPricing: boolean): Promise<void> {
    event.preventDefault();
    if (!createDraft) return;
    busy = true;
    dialogError = "";
    try {
      await VelaService.createModel({
        skipPricing,
        manufacturerId: createDraft.manufacturerId ?? "",
        manufacturerName: createDraft.manufacturerName ?? "",
        context: createDraft.context,
        capabilities: createDraft.capabilities,
        providerId: createEntry?.providerId ?? "", modelId: createDraft.modelId, sourceModelId: createEntry?.modelId ?? "", name: createDraft.name, kind: createDraft.kind, pricing: createDraft.pricing, originalPricing: createOriginalPricing});
      await load();
      addOpen = false;
    } catch (e) {
      dialogError = message(e);
    } finally {
      busy = false;
    }
  }
  /** 手动同步立即检查上游并应用来源价格，完成或失败均反馈；保留本地修改及失败原因。 */
  async function sync(): Promise<void> {
    busy = true;
    error = "";
    try {
      const result = await VelaService.syncModelPrices();
      await refreshCatalogState();
      await load();
      if (result.failures.length) {
        error = `部分模型未更新：${result.failures.join("；")}`;
        notify(`价格同步部分失败：${result.updated} 个模型同步成功，${result.failures.length} 个失败，原因见页面提示`);
      } else {
        notify("价格同步成功");
      }
    } catch (e) {
      error = `价格同步失败：${message(e)}`;
      notify(error);
    } finally {
      busy = false;
    }
  }
  /** 编辑使用独立草稿；等待写入或刷新完成后再打开，避免从旧列表创建草稿。 */
  function openEditor(m: Model, detail: boolean): void {
    if (busy || loading) return;
    restoredGroups = [];
    selected = m;
    draft = structuredClone($state.snapshot(m));
    originalPricing = structuredClone($state.snapshot(m.pricing));
    originalSourcePricing = structuredClone($state.snapshot(m.sourcePricing));
    sourceUpdated = false;
    readOnly = detail;
    dialogError = "";
    editorOpen = true;
  }
  /** 保存后重读；失败保留草稿并刷新列表，取消重开时可取得最新版本。 */
  async function save(event: SubmitEvent, skipPricing: boolean): Promise<void> {
    event.preventDefault();
    if (!draft) return;
    busy = true;
    dialogError = "";
    try {
      await VelaService.updateModel({
        id: draft.id,
        revision: draft.revision,
        editRevision: draft.editRevision,
        name: draft.name,
        skipPricing,
        pricing: draft.pricing,
        originalPricing,
        originalSourcePricing,
        restoreGroups: restoredGroups,
      });
      await load();
      editorOpen = false;
    } catch (e) {
      dialogError = message(e);
      await load();
    } finally {
      busy = false;
    }
  }
  /** 恢复操作与编辑草稿共同保存；无来源时在操作处直接反馈错误。 */
  function restore(group: string): void {
    if (!draft) return;
    dialogError = "";
    const source = draft.sourcePricing;
    const values = source[group as keyof Pricing];
    if (!draft.sourceAvailable || !Array.isArray(values) || !values.length) {
      dialogError = "没有可用的来源值，已保留本地配置";
      return;
    }
    const g = group as
      "base" | "tiers" | "modes" | "schedules" | "images" | "videos";
    Object.assign(draft.pricing, {
      [g]: structuredClone($state.snapshot(source[g])),
    });
    if (group === "schedules") draft.pricing.baseline = source.baseline;
    draft.overrides = draft.overrides.filter((v) => v !== group);
    restoredGroups = [...new Set([...restoredGroups, group])];
  }
  /** 确认后删除独立模型，取消不产生写入。 */
  async function remove(): Promise<void> {
    if (!selected) return;
    busy = true;
    dialogError = "";
    try {
      await VelaService.deleteModel(selected.id);
      await load();
      deleteOpen = false;
    } catch (e) {
      dialogError = message(e);
    } finally {
      busy = false;
    }
  }

  /** 能力名参与搜索，使用已记录能力，不从模型名称推断。 */
  function capabilityLabel(value: string): string {
    return (
      (
        {
          text: "文本",
          image: "视觉",
          tools: "工具",
          reasoning: "推理",
          audio: "音频",
          video: "视频",
          pdf: "文档",
        } as Record<string, string>
      )[value] ?? value
    );
  }
  /** 已知模型生产方用于品牌展示，未知生产方保留真实来源名称。 */
  function brand(model: Model): string {
    const lab = model.canonicalId.split("/")[0];
    return (
      (
        {
          anthropic: "Anthropic",
          openai: "OpenAI",
          google: "Google",
          deepseek: "DeepSeek",
          mistral: "Mistral",
          cohere: "Cohere",
          meta: "Meta",
        } as Record<string, string>
      )[lab ?? ""] ?? model.providerName
    );
  }
  /** 复制真实模型 ID，不复制用户自定义的显示名称。 */
  async function copyModelId(model: Model): Promise<void> {
    copiedModelId = "";
    try {
      await VelaService.copyText(model.modelId);
      copiedModelId = model.id;
    } catch (e) {
      error = `复制失败：${message(e)}`;
    }
  }

  /** 只读轮询本地状态和清单；代次改变时刷新已打开目录，编辑及创建草稿保持原样。 */
  async function refreshCatalogState(check = false): Promise<void> {
    if (!isMyGo() || polling || disposed) return;
    polling = true;
    try {
      const status = check
        ? await VelaService.checkModelCatalog()
        : await VelaService.modelCatalogStatus();
      const changed = catalogStatus !== null && status.generation !== catalogStatus.generation;
      if (disposed) return;
      // 先记录检查代次，后续读取失败也不重复消费；无缓存或检查失败时禁止轮询触发目录下载。
      catalogStatus = status;
      const nextModels = await VelaService.listModels();
      const nextCatalog = changed && addOpen && status.updatedAt && !status.error
        ? await VelaService.modelCatalog()
        : null;
      if (disposed) return;
      if (!busy) models = nextModels;
      if (nextCatalog) { catalog = nextCatalog; catalogError = ""; }
      // 检查成功、304 和失败均会推进代次，仅价格内容变化才提示当前模型来源更新。
      if (editorOpen && draft?.providerId && originalSourcePricing) {
        const latest = nextModels.find((model) => model.id === draft?.id);
        sourceUpdated = !!latest && JSON.stringify(latest.sourcePricing) !== JSON.stringify(originalSourcePricing);
      }
      if (addOpen && createEntry && createOriginalPricing && nextCatalog) {
        const latest = nextCatalog.find((entry) => entry.providerId === createEntry?.providerId && entry.modelId === createEntry?.modelId);
        createSourceUpdated = !!latest && JSON.stringify(latest.pricing) !== JSON.stringify(createOriginalPricing);
      }
      pollError = "";
    } catch (e) {
      if (!disposed) pollError = message(e);
    } finally {
      polling = false;
    }
  }

  onMount(() => {
    disposed = false;
    void load();
    void refreshCatalogState(true);
    const timer = setInterval(() => {
      if (!busy && document.visibilityState === "visible") void refreshCatalogState();
    }, 2000);
    const onVisible = () => {
      if (document.visibilityState === "visible") void refreshCatalogState(true);
    };
    document.addEventListener("visibilitychange", onVisible);
    const unsubscribeVisible = isMyGo() ? events.windowVisible.on(onVisible) : () => {};
    return () => {
      unsubscribeVisible();
      disposed = true;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisible);
    };
  });
</script>

<div class="list-page models-page">
  <PageHeader title="模型" description="统一管理模型与标准价格，调用成本按本地规则估算。" />
  <section class="list-surface" aria-label="模型列表">
  {#if !isMyGo()}<Alert.Root variant="info"><Alert.Description>
      浏览器预览 · 数据操作请在 Vela 桌面窗口中进行。
    </Alert.Description></Alert.Root>{/if}
  {#if error}<Alert.Root variant="destructive"><Alert.Description>
      {error}<Button variant="ghost" size="sm" onclick={() => void load()}
        >重试</Button
      >
    </Alert.Description></Alert.Root>{/if}
    <div class="model-toolbar">
      <div class="model-filters">
        <InputGroup.Root class="model-search">
          <InputGroup.Input
            aria-label="搜索模型"
            placeholder="搜索名称、ID、系列或能力"
            bind:value={query}
          />
          <InputGroup.Addon
            ><Search class="size-4" aria-hidden="true" /></InputGroup.Addon
          >
        </InputGroup.Root>
        <Select.Root type="single" bind:value={kind}>
          <Select.Trigger class="model-kind-filter" aria-label="模型类型"
            >{kinds[kind] ?? "全部类型"}</Select.Trigger
          >
          <Select.Content
            ><Select.Group
              ><Select.Item value="all">全部类型</Select.Item
              >{#each Object.entries(kinds) as [id, label]}<Select.Item
                  value={id}>{label}</Select.Item
                >{/each}</Select.Group
            ></Select.Content
          >
        </Select.Root>
      </div>
      <div class="model-actions">
        <Button
          variant="outline"
          size="sm"
          disabled={busy || catalogLoading || !isMyGo() || !models.length}
          onclick={() => void sync()}
          ><RefreshCw class={busy ? "animate-spin" : ""} />同步价格</Button
        >
        <Button
          variant="outline"
          size="sm"
          disabled={busy || !isMyGo()}
          onclick={() => void openCatalog()}><Plus />添加模型</Button>
      </div>
    </div>
    <!-- 独立滚动区需要键盘焦点，支持方向键与翻页键浏览列表。 -->
    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div class="list-scroll" role="region" aria-label="模型列表内容" tabindex="0">
    {#if loading}<p class="p-16 text-center text-muted-foreground">
        正在读取模型…
      </p>
    {:else if filtered.length === 0}<div
        class="flex flex-col items-center gap-3 px-6 py-20"
      >
        <Box class="size-10 text-muted-foreground" />
        <h2 class="font-semibold">
          {models.length ? "没有匹配的模型" : "添加你的第一个模型"}
        </h2>
        <p class="text-sm text-muted-foreground">
          {models.length
            ? "试试其他名称或类型"
            : "从在线目录带入模型资料和价格，或手动创建目录外的模型。"}
        </p>
        {#if !models.length}<div class="flex gap-2">
            <Button
              variant="outline"
              disabled={!isMyGo()}
              onclick={() => void openCatalog()}
              ><Plus />添加模型</Button>
          </div>{/if}
      </div>
    {:else}<Table.Root class="model-table"
        ><Table.Header
          ><Table.Row
            ><Table.Head>模型</Table.Head><Table.Head>能力</Table.Head
            ><Table.Head data-align="number">模型价格</Table.Head><Table.Head data-align="control"
              >操作</Table.Head
            ></Table.Row
          ></Table.Header
        ><Table.Body
          >{#each filtered as model (model.id)}<Table.Row
              ><Table.Cell class="model-main-cell">
                <div class="model-identity">
                  <ModelBrand id={model.manufacturerId || model.canonicalId.split("/")[0] || model.providerId}
                    initial={modelInitial(model.name, brand(model), !model.providerId)} />
                  <div class="model-identity-copy">
                    <div class="flex min-w-0 items-center gap-2">
                      <Hint overflowOnly text={model.name}>{#snippet children(props)}<strong {...props} class="min-w-0 truncate">{model.name}</strong>{/snippet}</Hint>
                      {#if model.catalogMatch && !model.matchIgnored}
                        <Button variant="live" size="xs" disabled={busy} title="在线目录已收录此模型，点击查看价格及模型信息差异" onclick={() => (linking = model)}>可关联</Button>
                      {/if}
                    </div>
                    <div class="model-id-row">
                      <Hint overflowOnly text={model.modelId}>{#snippet children(hintProps0)}<code {...hintProps0} >{model.modelId}</code>{/snippet}</Hint>
                      <Button onclick={() => void copyModelId(model)}
                        variant="ghost"
                        size="icon-xs"
                        aria-label={`复制模型 ID ${model.modelId}`}

                      >
                        {#if copiedModelId === model.id}<Check />{:else}<Copy
                          />{/if}
                      </Button>
                    </div>
                    <Hint overflowOnly text={model.family}>{#snippet children(props)}<small {...props} class="block truncate text-muted-foreground">系列 {model.family || "未知"}</small>{/snippet}</Hint>
                  </div>
                </div>
              </Table.Cell><Table.Cell class="model-capability-cell"
                ><ModelCapabilities values={model.capabilities} />
                <small class="mt-1 block truncate text-muted-foreground" title={model.context > 0 ? `${model.context} Token` : undefined}>
                  {kinds[model.kind] ?? model.kind} · 上下文 {model.context > 0 ? tokens(model.context) : "未知"}
                </small></Table.Cell
              ><Table.Cell class="model-price-cell" data-align="number"
                ><PriceSummary
                  pricing={model.pricing}
                  kind={model.kind}
                  modified={model.overrides.length > 0}
                />
                {#if !pricingReady(model.kind, model.pricing)}
                  <span class="text-xs text-muted-foreground">{model.pricing.base.length ? "基础价格不完整" : "基础价格未设置"}</span>
                {/if}</Table.Cell
              ><Table.Cell data-align="control"
                ><div class="model-row-actions">
                  <Button
                    variant="ghost"
                    size="row-action"
                    aria-label={`查看 ${model.name}`}
                    disabled={busy || loading}
                    onclick={() => openEditor(model, true)}><Eye /></Button
                  ><Button
                    variant="ghost"
                    size="row-action"
                    aria-label={`编辑 ${model.name}`}
                    disabled={busy || loading}
                    onclick={() => openEditor(model, false)}><Pencil /></Button
                  ><Button
                    variant="ghost"
                    size="row-action"
                    aria-label={`删除 ${model.name}`}
                    onclick={() => {
                      selected = model;
                      dialogError = "";
                      deleteOpen = true;
                    }}><Trash2 /></Button
                  >
                </div></Table.Cell
              ></Table.Row
            >{/each}</Table.Body
        ></Table.Root
      >{/if}
    </div>
    <div class="list-footer border-t px-4 py-3 text-xs text-muted-foreground">
      来源 {catalogStatus?.source || "basellm"} · 目录更新 {dateLabel(catalogStatus?.updatedAt ?? "")}
      {#if pollError}<p role="status" class="mt-1">读取更新状态失败：{pollError}</p>{/if}
      {#if catalogStatus?.refreshing}<span role="status"> · 正在检查更新…</span>{/if}
      {#if catalogStatus?.checkedAt}<span> · 最近成功检查 {dateLabel(catalogStatus.checkedAt)}</span>{/if}
      {#if catalogStatus?.error}<p role="status" class="mt-1">更新失败：{catalogStatus.error}，已保留本地数据。</p>{/if}
      {#if catalogStatus?.failures?.length}<p role="status" class="mt-1">部分模型未更新：{catalogStatus.failures.join("；")}</p>{/if}
    </div>
  </section>
</div>

<!-- 在线目录与确认表单保持相同宽高，切换不跳动；手动创建随内容收缩。 -->
<Dialog.Root bind:open={addOpen}>
  <Dialog.Content
    class={createDraft && !createEntry
      ? "flex max-h-[86dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-[min(760px,88vw)]"
      : "flex h-[min(86dvh,720px)] flex-col gap-0 overflow-hidden p-0 sm:max-w-[min(920px,88vw)]"}
  >
    <Dialog.Header class="h-16 shrink-0 flex-row items-center gap-4 border-b px-6 pr-16">
      {#if createEntry}
        <Button variant="ghost" size="sm" disabled={busy} onclick={() => void returnToCatalog()}><ArrowLeft />返回</Button>
      {/if}
      <Dialog.Title>{createEntry ? "查看配置" : "添加模型"}</Dialog.Title>
      {#if !createEntry}
        <ToggleGroup.Root type="single" variant="segmented" size="sm" spacing={1} aria-label="添加方式"
          value={createDraft ? "manual" : "online"} disabled={busy}
          onValueChange={(value) => {
            if (value === "manual") openManual();
            if (value === "online") void returnToCatalog();
          }}>
          <ToggleGroup.Item value="online">在线选择</ToggleGroup.Item>
          <ToggleGroup.Item value="manual">手动添加</ToggleGroup.Item>
        </ToggleGroup.Root>
      {/if}
      <Dialog.Description class="sr-only">选择目录模型或手动填写模型资料与价格</Dialog.Description>
    </Dialog.Header>
    <div bind:this={catalogPanel} class={createDraft ? "hidden" : "flex min-h-0 flex-1 flex-col px-6 pt-5"}>
      <ModelCatalog {catalog} {added} loading={catalogLoading} {busy} error={dialogError || catalogError}
        onretry={() => void openCatalog()} onmanual={openManual} onadd={quickAdd} onselect={selectForCreate} />
    </div>
    {#if createDraft}
      <div class="flex min-h-0 flex-1 flex-col">
        <ModelEditor bind:model={createDraft} {models} sourceUpdated={createSourceUpdated}
          {busy} error={dialogError} mode={createEntry ? "online" : "manual"}
          onsave={add} onrestore={restore} onclose={() => (addOpen = false)} />
      </div>
    {/if}
  </Dialog.Content>
</Dialog.Root>

<Dialog.Root bind:open={editorOpen}
  ><Dialog.Content
    class={readOnly
      ? "flex max-h-[86dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-[min(920px,88vw)]"
      : "flex max-h-[86dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-[min(760px,88vw)]"}
    ><Dialog.Header class="shrink-0 border-b px-6 py-5"
      ><Dialog.Title>{readOnly ? "模型详情" : "编辑模型"}</Dialog.Title
      ><Dialog.Description class="sr-only"
        >{draft?.modelId} · {draft?.providerName} · 来源同步 {dateLabel(
          draft?.syncedAt ?? "",
        )}</Dialog.Description
      ></Dialog.Header
    >
    {#if draft && readOnly}
      <div class="scroll-quiet min-h-0 overflow-y-auto p-6">
        <ModelDetails model={draft} onlink={() => { editorOpen = false; linking = draft; }} />
      </div>
      <Dialog.Footer class="shrink-0 border-t px-6 py-3.5"
        ><Button variant="outline" onclick={() => (editorOpen = false)}
          >关闭</Button
        ></Dialog.Footer
      >
    {:else if draft}<div class="flex min-h-0 flex-col">
        <ModelEditor
          bind:model={draft}
          {sourceUpdated}
          {busy}
          error={dialogError}
          onsave={save}
          onrestore={restore}
          onclose={() => (editorOpen = false)}
        />
      </div>{/if}
  </Dialog.Content></Dialog.Root
>
{#if linking?.catalogMatch}
  <CatalogLink model={linking} entry={linking.catalogMatch} onclose={() => (linking = null)}
    ondone={(updated, ignored) => {
      linking = null;
      models = models.map((m) => m.id === updated.id ? updated : m);
      notify(ignored ? "已忽略此匹配" : "已关联在线目录");
      void load();
    }} />
{/if}
<Dialog.Root bind:open={deleteOpen}
  ><Dialog.Content
    ><Dialog.Header
      ><Dialog.Title>删除模型？</Dialog.Title><Dialog.Description
        >将删除 {selected?.name} 的本地模型配置。取消则保持不变。</Dialog.Description
      ></Dialog.Header
    >{#if dialogError}<Alert.Root variant="destructive"><Alert.Description>
        {dialogError}
      </Alert.Description></Alert.Root>{/if}<Dialog.Footer
      ><Button variant="outline" onclick={() => (deleteOpen = false)}
        >取消</Button
      ><Button
        variant="destructive"
        disabled={busy}
        onclick={() => void remove()}>确认删除</Button
      ></Dialog.Footer
    ></Dialog.Content
  ></Dialog.Root
>
