<script lang="ts">
  import * as Alert from "$lib/components/ui/alert";
  import * as Empty from "$lib/components/ui/empty";
  import { onDestroy, untrack } from "svelte";
  import { Plus, Copy, Pencil, Trash2, X, Activity, RefreshCw } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button";
  import { Input } from "$lib/components/ui/input";
  import { Checkbox } from "$lib/components/ui/checkbox";
  import { Label } from "$lib/components/ui/label";
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import { updateSelection } from "./model-selection";
  import ModelSelection from "./ModelSelection.svelte";
  import MappingPriorityList from "./MappingPriorityList.svelte";
  import MappingRequestName from "./MappingRequestName.svelte";
  import ProviderModelTest from "./ProviderModelTest.svelte";
  import { Switch } from "$lib/components/ui/switch";
  import * as Dialog from "$lib/components/ui/dialog";
  import Choice from "./Choice.svelte";
  import { VelaService, type Model, type ProviderKey, type ProviderModel, type ProviderModelMappingsDraft, type ProviderModelsDraft } from "$lib/generated/mygo";
  /** 关联与映射由同一供应商拥有；页面只保存真实后端配置。 */
  let { providerID, keys, models, mappingTab, testResults = [], testResultsError = "", reload, notify }: {
    /** 复用供应商抽屉批量读取的 Key 状态和权限模式。 */
    keys: ProviderKey[];
    providerID: string; models: ProviderModel[]; mappingTab: boolean;
    /** 后端最近结果及独立读取错误；读取失败不影响模型配置。 */
    testResults?: Awaited<ReturnType<typeof VelaService.providerModelTestResults>>; testResultsError?: string;
    reload: () => Promise<void>; notify: (message: string) => void;
  } = $props();
  /** 弹窗与删除确认各持有自己的草稿，父抽屉保持挂载。 */
  let dialog = $state<"associate" | "mapping" | "">("");
  let deleting = $state<ProviderModel | null>(null);
  /** 行内测试固定模型，关闭后保留父层最近结果。 */
  let testing = $state<ProviderModel | null>(null);
  /** 行内解除关联的确认目标，独立于映射删除及编辑草稿。 */
  let unlinking = $state<ProviderModel | null>(null);
  let discard = $state(false), busy = $state(false), error = $state("");
  let allModels = $state<Model[]>([]), selected = $state<string[]>([]);
  /** 每次打开关联弹窗默认不授权；仅启用且使用指定权限的 Key 可选。 */
  let grantMode = $state("keep"), grantIDs = $state<string[]>([]);
  const eligibleKeys = $derived(keys.filter((key) => key.enabled && !key.allModels));
  /** 当前关联和草稿按稳定身份比较，勾选和筛选都不改动已保存的映射。 */
  const associated = $derived(new Set(models.map((model) => model.modelId)));
  const selectedIDs = $derived(new Set(selected));
  const added = $derived(selected.some((id) => !associated.has(id)));
  const associationRows = $derived(allModels.map((model) => ({
    id: model.id, name: model.name, modelName: model.modelId, kind: model.kind,
    status: associated.has(model.id)
      ? (selectedIDs.has(model.id) ? "已关联" : "将移除")
      : (selectedIDs.has(model.id) ? "将添加" : ""),
  })));
  const selectedKeys = $derived(eligibleKeys.filter((key) => grantIDs.includes(key.id)).map((key) => key.id));
  const missingKey = $derived(dialog === "associate" && added && grantMode === "selected_keys" && !selectedKeys.length);
  let query = $state("");
  let mappingScope = $state("all"), hidden = $state<string[]>([]);
  let drafts = $state<ProviderModelMappingsDraft[]>([]), original = $state("");
  /** 展开项只影响展示，不会写入持久化配置。 */
  let expanded = $state<string[]>([]);
  /** 上游候选及查询反馈独立于映射草稿；失败保留同一供应商上次成功的列表。 */
  let upstreamNames = $state<string[]>([]), upstreamLoading = $state(false), upstreamError = $state(""), upstreamWarning = $state("");
  /** 请求序号隔离供应商切换及重试，过期结果不覆盖当前候选。 */
  let upstreamRequest = 0;
  $effect(() => {
    providerID;
    upstreamRequest++;
    upstreamNames = []; upstreamError = ""; upstreamWarning = ""; upstreamLoading = false;
  });
  $effect(() => {
    if (dialog === "mapping") {
      const owner = providerID;
      untrack(() => void loadUpstream(false, owner));
    }
  });
  onDestroy(() => upstreamRequest++);
  /** 关联模式以集合比较，映射模式以完整有序草稿比较。 */
  const changed = $derived(dialog === "associate"
    ? JSON.stringify([...selected].sort()) !== original
    : JSON.stringify(drafts) !== original);
  const modifiedCount = $derived(drafts.filter((draft) => JSON.stringify(draft.mappings) !== JSON.stringify(models.find((model) => model.modelId === draft.modelId)?.mappings ?? [])).length);
  const mappingRows = $derived(drafts.filter((draft) => {
    const model = models.find((item) => item.modelId === draft.modelId);
    const modified = JSON.stringify(draft.mappings) !== JSON.stringify(model?.mappings ?? []);
    return !hidden.includes(draft.modelId) && `${model?.name} ${model?.modelName} ${draft.mappings.map((item) => item.requestName).join(" ")}`.toLowerCase().includes(query.toLowerCase()) && (mappingScope === "all" || mappingScope === "mapped" && draft.mappings.length > 0 || mappingScope === "unmapped" && !draft.mappings.length || mappingScope === "modified" && modified);
  }));
  /** 最近结果使用服务端完成时间，悬停显示完整时间；缺少结果不推断失败。 */
  function testStatus(modelID: string): string {
    const result = testResults.find((item) => item.modelId === modelID);
    if (!result) return testResultsError ? "测试记录读取失败" : "尚未测试";
    const state = result.state === "success" ? "成功" : result.state === "failed" ? "失败" : "已取消";
    return `${state} · ${new Date(result.completedAt).toLocaleTimeString("zh-CN", {hour:"2-digit", minute:"2-digit", hour12:false})}`;
  }
  /** 返回可读错误，同时保留弹窗中的未保存草稿。 */
  function message(cause: unknown): string { return cause instanceof Error ? cause.message : String(cause); }
  /** 打开关联管理只读取本地统一模型，不发现上游模型。 */
  async function associate(): Promise<void> {
    error = "";
    try {
      allModels = await VelaService.listModels(); selected = models.map((model) => model.modelId);
      grantMode = "keep"; grantIDs = [];
      original = JSON.stringify([...selected].sort()); query = ""; dialog = "associate";
    } catch (cause) { notify(message(cause)); }
  }
  /** 工作台读取当前已保存映射；定位只改变搜索，不排除其他行的草稿。 */
  function editMappings(model?: ProviderModel): void {
    drafts = models.map((item) => ({modelId: item.modelId, mappings: item.mappings.map((mapping) => ({...mapping}))}));
    original = JSON.stringify(drafts); query = model?.modelName ?? ""; mappingScope = "all"; hidden = []; error = ""; dialog = "mapping";
  }
  /** 打开工作台复用成功缓存，手动刷新跳过缓存；任意失败都不覆盖候选或草稿。 */
  async function loadUpstream(forceRefresh = false, owner = providerID): Promise<void> {
    const request = ++upstreamRequest;
    upstreamLoading = true; upstreamError = "";
    try {
      const result = await VelaService.providerUpstreamModels(owner, forceRefresh);
      if (request !== upstreamRequest || owner !== providerID) return;
      upstreamNames = result.modelNames; upstreamWarning = result.warning;
    } catch (cause) {
      if (request === upstreamRequest && owner === providerID) upstreamError = message(cause);
    } finally { if (request === upstreamRequest) upstreamLoading = false; }
  }
  /** 修改指定范围，保留隐藏模型；撤回所有新增项后重置授权，避免随后误授。 */
  function selectAll(checked: boolean, ids: string[]): void {
    selected = updateSelection(selected, checked, ids);
    if (!added) { grantMode = "keep"; grantIDs = []; }
  }
  /** 切换策略即清空上一次选择的 Key，不随其他策略提交。 */
  function setGrantMode(mode: string): void {
    if (mode && mode !== grantMode) { grantMode = mode; grantIDs = []; }
  }
  /** 保存前校验父供应商及所有目标，实际原子性由 Go 事务保证。 */
  async function save(): Promise<void> {
    busy = true; error = "";
    try {
      if (dialog === "associate") {
        const draft: ProviderModelsDraft = {
          modelIds: selected, newModelPermission: added ? grantMode : "keep",
          permissionKeyIds: added && grantMode === "selected_keys" ? selectedKeys : [],
        };
        await VelaService.saveProviderModels(providerID, draft);
        grantMode = "keep"; grantIDs = [];
      } else await VelaService.saveProviderModelMappings(providerID, drafts);
      dialog = ""; await reload(); notify("已保存模型配置");
    } catch (cause) { error = message(cause); } finally { busy = false; }
  }
  /** 未保存时，关闭、取消、遮罩与 Esc 都进入同一放弃确认。 */
  function close(): void { if (busy) return; if (changed) discard = true; else dialog = ""; }
  /** 模型启停即时保存，不移除关联、权限或映射。 */
  async function setEnabled(model: ProviderModel, value: boolean): Promise<void> {
    busy = true;
    try { await VelaService.setProviderModelEnabled(providerID, model.modelId, value); await reload(); }
    catch (cause) { notify(message(cause)); } finally { busy = false; }
  }
  /** 快捷解除关联复用完整关联保存入口，与关联弹窗取消勾选的清理语义一致。 */
  async function unlinkModel(): Promise<void> {
    if (!unlinking || busy) return;
    busy = true; error = "";
    try {
      await VelaService.saveProviderModels(providerID, {modelIds: models.filter((model) => model.modelId !== unlinking?.modelId).map((model) => model.modelId)});
      unlinking = null;
      await reload();
      notify("已解除模型关联");
    } catch (cause) { error = message(cause); } finally { busy = false; }
  }
  /** 展开列表直接保存当前模型映射；重读成功后同步主行数量，错误交给列表回退并提示。 */
  async function saveInlineMappings(model: ProviderModel, mappings: ProviderModelMappingsDraft["mappings"]): Promise<void> {
    busy = true;
    try {
      await VelaService.saveProviderModelMappings(providerID, [{modelId:model.modelId,mappings}]);
      await reload();
    } finally { busy = false; }
  }
  /** 选择和手填共用有序草稿，拒绝空名和同模型重复名，不修改其他模型。 */
  function addMapping(draft: ProviderModelMappingsDraft, name: string): void {
    name = name.trim();
    if (!name) throw new Error("上游请求名不能为空");
    if (draft.mappings.some((mapping) => mapping.requestName === name)) throw new Error("此请求名已添加");
    draft.mappings = [...draft.mappings, {requestName: name, priority: draft.mappings.length + 1}];
  }
  /** 删除模型全部映射后恢复默认请求名，关联保持。 */
  async function deleteMappings(): Promise<void> {
    if (!deleting) return; busy = true; error = "";
    try { await VelaService.saveProviderModelMappings(providerID, [{modelId: deleting.modelId, mappings: []}]); deleting = null; await reload(); notify("已删除映射，恢复默认请求名"); }
    catch (cause) { error = message(cause); } finally { busy = false; }
  }
  /** 模型 ID 复制使用桌面剪贴板，不生成业务数据。 */
  async function copy(value: string): Promise<void> { try { await VelaService.copyText(value); notify("已复制模型 ID"); } catch (cause) { notify(message(cause)); } }
</script>
<div class="provider-section-heading"><h3>{mappingTab ? "模型映射" : "模型列表"}</h3><Button variant="outline" size="sm" onclick={() => mappingTab ? editMappings() : associate()}><Plus data-icon="inline-start" />{mappingTab ? "管理映射" : "关联模型"}</Button></div>
<div class="provider-surface provider-model-list">
  {#each models as model (model.modelId)}
    <div class="provider-model-row relative">
      {#if mappingTab && model.mappings.length}
        <Button class="absolute inset-0 h-full" size="row" variant="ghost" aria-label={`${expanded.includes(model.modelId) ? "收起" : "展开"} ${model.name} 的映射`} aria-expanded={expanded.includes(model.modelId)} onclick={() => expanded = expanded.includes(model.modelId) ? expanded.filter((id) => id !== model.modelId) : [...expanded, model.modelId]} />
      {/if}
      <div class={mappingTab ? "pointer-events-none relative min-w-0 flex-1" : "min-w-0 flex-1"}><p class="text-xs font-medium">{model.name}</p><div class="flex items-center gap-1"><code>{model.modelName}</code>{#if !mappingTab}<Button size="icon-xs" variant="ghost" aria-label={`复制 ${model.modelName}`} onclick={() => copy(model.modelName)}><Copy /></Button>{/if}</div></div>
      {#if mappingTab}<span class="pointer-events-none relative text-xs text-muted-foreground">{model.mappings.length} 个映射</span><Button size="icon-xs" variant="ghost" class="relative" aria-label={`编辑 ${model.name} 映射`} onclick={() => editMappings(model)}><Pencil /></Button><Button size="icon-xs" variant="ghost" disabled={!model.mappings.length} class="relative" aria-label={`删除 ${model.name} 映射`} onclick={() => { deleting = model; error = ""; }}><Trash2 /></Button>
      {:else}{@const testResult = testResults.find((item) => item.modelId === model.modelId)}<span  class={`shrink-0 text-[11px] ${testResult?.state === "success" ? "text-primary" : testResult?.state === "failed" ? "text-destructive" : "text-muted-foreground"}`} >{testStatus(model.modelId)}</span><Button onclick={() => testing = model} variant="ghost" size="icon-xs" disabled={busy}  aria-label={`测试 ${model.name} 连通性`} ><Activity /></Button><Switch checked={model.enabled} disabled={busy} aria-label={`${model.enabled ? "停用" : "启用"}模型 ${model.name}`} onCheckedChange={(value) => setEnabled(model, value)} /><Button variant="outline" size="xs" disabled={busy} aria-label={`管理映射 · ${model.name}`} onclick={() => editMappings(model)}>管理映射</Button><Button onclick={() => { unlinking = model; error = ""; }} variant="ghost" size="icon-xs" disabled={busy}  aria-label={`解除 ${model.name} 的关联`} ><Trash2 /></Button>{/if}
    </div>
    {#if mappingTab && model.mappings.length > 0 && expanded.includes(model.modelId)}
      <div class="border-t bg-muted/30 px-4 py-3">
        <MappingPriorityList mappings={model.mappings} disabled={busy} oncommit={(mappings) => saveInlineMappings(model,mappings)} />
      </div>
    {/if}
  {:else}<Empty.Root>尚未关联模型。请先在模型页创建统一模型，再在此关联。</Empty.Root>{/each}
</div>
<Dialog.Root open={dialog !== ""} onOpenChange={(value) => { if (!value) close(); }}>
  <Dialog.Content class="provider-form-dialog" showCloseButton={!busy}>
    <Dialog.Header><Dialog.Title>{dialog === "associate" ? "关联模型" : "管理模型映射"}</Dialog.Title><Dialog.Description>{dialog === "associate" ? "勾选表示关联，取消勾选将清理对应映射和指定 Key 权限。" : "维护上游请求名，拖动调整优先级，统一保存后生效。"}</Dialog.Description></Dialog.Header>
    <div class={dialog === "associate" ? "provider-selection-body" : "min-h-0 overflow-auto"}>
      {#if dialog === "mapping"}<div class="provider-tools provider-mapping-filters mb-4"><Input aria-label="搜索模型映射" bind:value={query} placeholder="搜索模型名称、ID或请求名" />
        <Choice bind:value={mappingScope} label="映射筛选" options={[{value:"all",label:"全部模型"},{value:"mapped",label:"已映射"},{value:"unmapped",label:"未映射"},{value:"modified",label:"已修改"}]} />
        <Button variant="ghost" size="icon-sm" aria-label="刷新上游模型" aria-busy={upstreamLoading} disabled={upstreamLoading || busy} onclick={() => loadUpstream(true)}><RefreshCw class={upstreamLoading ? "animate-spin" : ""} /></Button>
      </div>{/if}
      {#if dialog === "associate"}
        <ModelSelection models={associationRows} {selected} disabled={busy} emptyText="尚无统一模型，请先在模型页创建。" onselect={(id, checked) => selectAll(checked, [id])} onselectall={selectAll} />
        <section class="grid shrink-0 gap-2" aria-label="新增模型的 Key 权限">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-sm font-medium">新增模型的 Key 权限</span>
            <ToggleGroup.Root type="single" value={grantMode} disabled={busy || !added} variant="segmented" size="sm" spacing={1} aria-label="新增模型授权范围" onValueChange={setGrantMode}>
              <ToggleGroup.Item value="keep">不修改</ToggleGroup.Item>
              <ToggleGroup.Item value="selected_keys">指定 Key</ToggleGroup.Item>
              <ToggleGroup.Item value="all_enabled_keys">全部启用 Key</ToggleGroup.Item>
            </ToggleGroup.Root>
          </div>
          <p class="text-xs text-muted-foreground">仅为本次新增的模型授权，只影响启用且使用指定模型权限的 Key。</p>
          {#if grantMode === "selected_keys"}
            <div class="flex max-h-20 flex-wrap gap-x-4 gap-y-2 overflow-auto p-1">
              {#each eligibleKeys as key (key.id)}
                <Label variant="content" class="flex min-w-0 items-center gap-2">
                  <Checkbox disabled={busy} checked={grantIDs.includes(key.id)} onCheckedChange={(value) => grantIDs = updateSelection(grantIDs, value === true, [key.id])} />
                  <span class="truncate">{key.name}</span>
                </Label>
              {:else}<span class="text-xs text-muted-foreground">没有启用且使用指定模型权限的 Key</span>{/each}
            </div>
          {/if}
        </section>
      {:else}
        <div class="mb-3 flex flex-wrap items-center gap-2 text-xs text-muted-foreground"><span>{modifiedCount} 个模型有改动</span><Button variant="ghost" size="sm" onclick={() => drafts = JSON.parse(original)}>重置草稿</Button>{#if hidden.length}<Button variant="ghost" size="sm" onclick={() => hidden = []}>恢复隐藏的 {hidden.length} 个模型</Button>{/if}</div>
        {#each mappingRows as draft (draft.modelId)}{@const model = models.find((item) => item.modelId === draft.modelId)!}
          <section class="mb-4 rounded-lg border p-4"><header class="mb-3 flex items-center gap-2"><div class="min-w-0 flex-1"><h4 class="text-xs font-semibold">{model.name}</h4><code class="text-[11px] text-muted-foreground">{model.modelName}</code></div><Button variant="ghost" size="icon-xs" aria-label={`暂时隐藏 ${model.name}`} onclick={() => hidden = [...hidden, draft.modelId]}><X /></Button></header>
            <MappingPriorityList mappings={draft.mappings} disabled={busy} editable oncommit={async (mappings) => {draft.mappings = mappings;}}>
              {#snippet nameEditor(name, excluded, locked, onselect)}
                <MappingRequestName value={name} names={upstreamNames} {excluded} disabled={locked} loading={upstreamLoading} queryError={upstreamError} warning={upstreamWarning} label={`${model.name} 的请求名 ${name}`} {onselect} onretry={() => void loadUpstream(true)} />
              {/snippet}
            </MappingPriorityList>
            <div class="mt-2"><MappingRequestName names={upstreamNames} excluded={draft.mappings.map((mapping) => mapping.requestName)} disabled={busy} loading={upstreamLoading} queryError={upstreamError} warning={upstreamWarning} label={`为 ${model.name} 添加映射`} onselect={(name) => addMapping(draft, name)} onretry={() => void loadUpstream(true)} /></div>
          </section>
        {:else}<p class="py-6 text-center text-xs text-muted-foreground">没有符合条件的模型。</p>{/each}
      {/if}
      {#if error}<Alert.Root variant="inline-error"><Alert.Description>{error}</Alert.Description></Alert.Root>{/if}
    </div>
    <Dialog.Footer><Button variant="outline" disabled={busy} onclick={close}>取消</Button><Button disabled={!changed || busy || missingKey} onclick={save}>{busy ? "保存中…" : "保存更改"}</Button></Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
<Dialog.Root open={discard} onOpenChange={(value) => discard = value}><Dialog.Content><Dialog.Header><Dialog.Title>放弃未保存的修改？</Dialog.Title><Dialog.Description>当前草稿尚未保存，放弃后原有配置保持不变。</Dialog.Description></Dialog.Header><Dialog.Footer><Button variant="outline" onclick={() => discard = false}>继续编辑</Button><Button variant="destructive" onclick={() => {discard=false;dialog="";}}>放弃修改</Button></Dialog.Footer></Dialog.Content></Dialog.Root>
<Dialog.Root open={deleting !== null} onOpenChange={(value) => {if (!busy && !value) deleting=null;}}><Dialog.Content><Dialog.Header><Dialog.Title>删除模型映射？</Dialog.Title><Dialog.Description>将删除 {deleting?.mappings.map((mapping) => mapping.requestName).join("、")}，并恢复默认请求名，保留模型关联。</Dialog.Description></Dialog.Header>{#if error}<Alert.Root variant="inline-error"><Alert.Description>{error}</Alert.Description></Alert.Root>{/if}<Dialog.Footer><Button variant="outline" disabled={busy} onclick={() => deleting=null}>取消</Button><Button variant="destructive" disabled={busy} onclick={deleteMappings}>确认删除</Button></Dialog.Footer></Dialog.Content></Dialog.Root>

<Dialog.Root open={unlinking !== null} onOpenChange={(value) => {if (!busy && !value) unlinking = null;}}>
  <Dialog.Content showCloseButton={!busy} interactOutsideBehavior={busy ? "ignore" : "close"} escapeKeydownBehavior={busy ? "ignore" : "close"}>
    <Dialog.Header><Dialog.Title>解除模型关联？</Dialog.Title><Dialog.Description>将解除“{unlinking?.name}”与当前供应商的关联，并清理对应映射和指定 Key 权限。统一模型本身保留。</Dialog.Description></Dialog.Header>
    {#if error}<Alert.Root variant="inline-error"><Alert.Description>{error}</Alert.Description></Alert.Root>{/if}
    <Dialog.Footer><Button variant="outline" disabled={busy} onclick={() => unlinking = null}>取消</Button><Button variant="destructive" disabled={busy} onclick={unlinkModel}>{busy ? "解除中…" : "确认解除"}</Button></Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>

{#if testing}<ProviderModelTest providerID={providerID} model={testing} onclose={() => testing = null} oncompleted={reload}/>{/if}
