<script lang="ts">
  import { Search } from "@lucide/svelte";
  import { Label } from "$lib/components/ui/label";
  import { Button } from "$lib/components/ui/button";
  import { Checkbox } from "$lib/components/ui/checkbox";
  import * as InputGroup from "$lib/components/ui/input-group";
  import { kinds } from "$lib/models/display";
  import Choice from "./Choice.svelte";
  import { filterModels, type SelectionModel } from "./model-selection";

  /** 模型关联与 Key 权限共用筛选，勾选状态由父弹窗统一保存。 */
  let { models, selected, disabled = false, emptyText, onselect, onselectall }: {
    /** 全部可选模型。 */
    models: SelectionModel[];
    /** 当前全局勾选集合。 */
    selected: string[];
    /** 全部模式或正在保存时禁止更改勾选，仍可搜索。 */
    disabled?: boolean;
    /** 没有可选模型时的业务提示。 */
    emptyText: string;
    /** 更新一个模型。 */
    onselect: (id: string, checked: boolean) => void;
    /** 全选框仅传可见项，清空选择传全部模型。 */
    onselectall: (checked: boolean, ids: string[]) => void;
  } = $props();
  /** 搜索和类型只影响当前列表及全选框，不影响已选总数。 */
  let query = $state(""), kind = $state("all");
  const options = [{ value: "all", label: "全部类型" }, ...Object.entries(kinds).map(([value, label]) => ({ value, label }))];
  const visible = $derived(filterModels(models, query, kind));
  const checkedIDs = $derived(new Set(selected));
  const visibleCount = $derived(visible.filter((model) => checkedIDs.has(model.id)).length);
  const allSelected = $derived(visible.length > 0 && visibleCount === visible.length);
</script>

<div class="flex items-center gap-2">
  <InputGroup.Root>
    <InputGroup.Input aria-label="搜索模型名称或 ID" placeholder="搜索模型名称或 ID" bind:value={query} />
    <InputGroup.Addon><Search /></InputGroup.Addon>
  </InputGroup.Root>
  <div class="w-32 shrink-0"><Choice label="模型类型" {options} bind:value={kind} /></div>
</div>
<div class="provider-selection">
  <div class="provider-selection-toolbar">
    <Label variant="content" class="flex items-center gap-3">
      <Checkbox disabled={disabled || !visible.length} checked={allSelected} indeterminate={visibleCount > 0 && !allSelected} onCheckedChange={(checked) => onselectall(checked === true, visible.map((model) => model.id))} />
      <span>全选当前结果</span>
    </Label>
    <span class="text-xs text-muted-foreground" aria-live="polite">已选 {selected.length} / {models.length}</span>
    <Button variant="ghost" size="xs" disabled={disabled || !selected.length} onclick={() => onselectall(false, models.map((model) => model.id))}>清空全部勾选</Button>
  </div>
  <div class="min-h-0 overflow-y-auto">
    {#each visible as model (model.id)}
      <Label variant="content" class="provider-check-row">
        <Checkbox disabled={disabled} checked={checkedIDs.has(model.id)} onCheckedChange={(value) => onselect(model.id, value === true)} />
        <span class="min-w-0 flex-1"><strong class="block font-medium break-words">{model.name}</strong><code class="text-[11px] text-muted-foreground break-all">{model.modelName}</code></span>
        {#if model.status}<small class="shrink-0 text-muted-foreground">{model.status}</small>{/if}
      </Label>
    {:else}<p class="p-5 text-xs text-muted-foreground">{models.length ? "没有匹配的模型" : emptyText}</p>{/each}
  </div>
</div>

<style>
  .provider-selection-toolbar { display:flex; align-items:center; flex-wrap:wrap; gap:8px 16px; padding:9px 15px; border-bottom:1px solid var(--border); background:var(--muted); }
  .provider-selection-toolbar :global(button[data-slot=button]) { margin-left:auto; }
</style>
