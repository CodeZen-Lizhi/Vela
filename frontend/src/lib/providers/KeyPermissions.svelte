<script lang="ts">
  import * as Alert from "$lib/components/ui/alert";
  import { onMount } from "svelte";
  import { Button } from "$lib/components/ui/button";
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import ModelSelection from "./ModelSelection.svelte";
  import { updateSpecified } from "./model-selection";
  import * as Dialog from "$lib/components/ui/dialog";
  import { VelaService, type ProviderKey, type ProviderModel, type ProviderModelPermissions } from "$lib/generated/mygo";

  /** 权限模式与集合分开保存，指定零个与全部不混同。 */
  let { item, models, onclose, onsaved }: {item: ProviderKey; models: ProviderModel[]; onclose: () => void; onsaved: () => Promise<void>} = $props();
  let permission = $state<ProviderModelPermissions>({allModels: true, modelIds: []});
  let original = $state(""), error = $state("");
  let loading = $state(true), busy = $state(false), discard = $state(false);
  /** 旧配置的指定列表为空时，提示当前没有可用模型。 */
  let removedSelection = $state(false);
  /** 排序后比较模式与集合，勾选顺序变化不视为权限变化。 */
  function snapshot(value: ProviderModelPermissions): string {
    return JSON.stringify([value.allModels, [...value.modelIds].sort()]);
  }
  const changed = $derived(!!original && snapshot(permission) !== original);
  onMount(async () => {
    try {
      permission = await VelaService.providerKeyModelPermissions(item.id);
      original = snapshot(permission);
      removedSelection = !permission.allModels && !permission.modelIds.length;
    } catch (cause) { error = String(cause); } finally { loading = false; }
  });
  /** 显式切换模式时清空指定集合，不能沿用全部模式的展示勾选。 */
  function setMode(mode: string): void {
    if (mode === (permission.allModels ? "all" : "specified")) return;
    if (mode === "all" || mode === "specified") permission = { allModels: mode === "all", modelIds: [] };
  }
  /** 单选和批量操作均只修改指定权限中的目标模型。 */
  function selectModels(checked: boolean, ids: string[]): void {
    permission = updateSpecified(permission.modelIds, checked, ids);
  }
  /** 与后端归属约束一致，只保存当前 Key 的权限。 */
  async function save(): Promise<void> { busy=true;error="";try {await VelaService.saveProviderKeyModelPermissions(item.id,permission);await onsaved();onclose();}catch(cause){error=String(cause);}finally{busy=false;} }
  /** 所有退出入口统一确认未保存改动。 */
  function close(): void {if(busy)return;if(changed)discard=true;else onclose();}
</script>

<Dialog.Root open onOpenChange={(value)=>{if(!value)close();}}>
  <Dialog.Content class="provider-form-dialog" showCloseButton={!busy}>
    <Dialog.Header>
      <Dialog.Title>模型权限 · {item.name}</Dialog.Title>
      <Dialog.Description>全部模型包含以后新增的关联。指定模型仅允许已勾选的模型，选中 0 个时无法调用任何模型。</Dialog.Description>
    </Dialog.Header>
    {#if loading}<p class="text-sm text-muted-foreground">正在读取权限…</p>
    {:else if original}
      <div class="provider-selection-body">
        <ToggleGroup.Root type="single" value={permission.allModels ? "all" : "specified"} disabled={busy} variant="segmented" size="sm" spacing={1} aria-label="模型权限模式" onValueChange={setMode}>
          <ToggleGroup.Item value="all">全部模型</ToggleGroup.Item>
          <ToggleGroup.Item value="specified">指定模型</ToggleGroup.Item>
        </ToggleGroup.Root>
        {#if removedSelection && !changed}<p class="text-xs text-muted-foreground">当前指定模型为 0 个，可能是之前选择的模型已被移除。请重新选择模型或切换为全部模型。</p>{/if}
        <ModelSelection models={models.map((model) => ({id: model.modelId, name: model.name, modelName: model.modelName, kind: model.kind}))}
          selected={permission.allModels ? models.map((model) => model.modelId) : permission.modelIds}
          disabled={busy || permission.allModels} emptyText="暂无关联模型"
          onselect={(id, checked) => selectModels(checked, [id])} onselectall={selectModels} />
      </div>
    {/if}
    {#if error}<Alert.Root variant="inline-error"><Alert.Description>{error}</Alert.Description></Alert.Root>{/if}
    <Dialog.Footer><Button variant="outline" disabled={busy} onclick={close}>取消</Button><Button disabled={!changed||busy||loading} onclick={save}>{busy ? "保存中…" : "保存更改"}</Button></Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
<Dialog.Root open={discard} onOpenChange={(value)=>discard=value}><Dialog.Content><Dialog.Header><Dialog.Title>放弃权限修改？</Dialog.Title><Dialog.Description>未保存的权限不会生效。</Dialog.Description></Dialog.Header><Dialog.Footer><Button variant="outline" onclick={()=>discard=false}>继续编辑</Button><Button variant="destructive" onclick={onclose}>放弃修改</Button></Dialog.Footer></Dialog.Content></Dialog.Root>
