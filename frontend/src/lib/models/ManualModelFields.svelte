<script lang="ts">
  import { onMount } from "svelte";
  import { ChevronDown, CopyPlus } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button";
  import { Checkbox } from "$lib/components/ui/checkbox";
  import { Label } from "$lib/components/ui/label";
  import { Input } from "$lib/components/ui/input";
  import * as Select from "$lib/components/ui/select";
  import * as Command from "$lib/components/ui/command";
  import * as Popover from "$lib/components/ui/popover";
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import * as Field from "$lib/components/ui/field";
  import type { Model, Pricing } from "$lib/generated/mygo";
  import { kinds } from "./display";
  import { brands } from "./brands";
  import { suggestModel } from "./model-suggestion";

  /** 仅向手动草稿写入用户选择的展示资料和可选价格，不转移关联身份。 */
  let { model = $bindable(), models, onfill }: {
    model: Model;
    models: Model[];
    /** 重新填充后清理旧校验与跳过价格选择。 */
    onfill: () => void;
  } = $props();

  /** 本弹窗独立的控件 ID，名称和厂商一经用户指定即停止自动覆盖。 */
  const prefix = $props.id();
  let nameEdited = $state(false);
  let brandEdited = $state(false);
  const brand = $derived(brands.find(item => item.id === model.manufacturerId));
  /** 参考模型与厂商采用可搜索的独立选择器。带入价格必须每次主动选择。 */
  let fillOpen = $state(false);
  let brandOpen = $state(false);
  let includePrices = $state(false);
  /** 切换类型时暂存之前输入的价格，避免把不同计费单位混在一起。 */
  const priceDrafts = new Map<string, Pricing>();

  /** 仅在用户切换类型时切换对应价格草稿。 */
  function changeKind(kind: string) {
    if (!kind || kind === model.kind) return;
    priceDrafts.set(model.kind, model.pricing);
    model.kind = kind;
    model.pricing = priceDrafts.get(kind) ?? {
      base: [], tiers: [], modes: [], schedules: [], baseline: "", images: [], videos: [],
    };
    onfill();
  }

  /** 保存独立的模型生产厂商，不把它当作同步来源。 */
  function setBrand(id: string, name = "") {
    model.manufacturerId = id;
    model.manufacturerName = brands.find(item => item.id === id)?.label ?? name;
  }

  /** 只填写可编辑的名称和厂商建议，不推断类型、能力或价格。 */
  function suggest(id: string) {
    const suggestion = suggestModel(id);
    if (!nameEdited) model.name = suggestion.name;
    if (!brandEdited) setBrand(suggestion.brandId);
  }

  onMount(() => {
    nameEdited = !!model.name;
    brandEdited = !!model.manufacturerId;
    suggest(model.modelId);
  });

  /** 按目标类型复用资料，深复制价格避免编辑联动；保留目标 ID 和名称。 */
  function fillFrom(reference: Model) {
    const brandId = reference.manufacturerId || reference.canonicalId.split("/")[0] || (reference.official ? reference.providerId : "");
    setBrand(brandId, reference.manufacturerName || (reference.official ? reference.providerName : brandId));
    brandEdited = !!brandId;
    changeKind(reference.kind);
    model.context = reference.context;
    model.capabilities = [...reference.capabilities];
    if (includePrices) model.pricing = structuredClone($state.snapshot(reference.pricing));
    onfill();
    fillOpen = false;
  }
</script>

{#if models.length}
  <div>
    <Popover.Root bind:open={fillOpen} onOpenChange={(next) => { if (next) includePrices = false; }}>
      <Popover.Trigger>
        {#snippet child({ props })}
          <Button {...props} variant="outline" size="sm"><CopyPlus />从已有模型填充<ChevronDown /></Button>
        {/snippet}
      </Popover.Trigger>
      <Popover.Content align="start" class="w-[min(380px,80vw)] gap-2 p-2">
        <Label class="px-2 py-1"><Checkbox bind:checked={includePrices} />同时带入价格（替换当前价格）</Label>
        <Command.Root label="从已有模型填充">
          <Command.Input placeholder="搜索模型名称或 ID" />
          <Command.List>
            <Command.Empty>未找到已有模型</Command.Empty>
            <Command.Group>
              {#each models as reference (reference.id)}
                <Command.Item value={reference.id} keywords={[reference.name, reference.modelId]} onSelect={() => fillFrom(reference)}>
                  <span class="min-w-0 truncate">{reference.name}<small class="block truncate text-muted-foreground">{reference.modelId}</small></span>
                </Command.Item>
              {/each}
            </Command.Group>
          </Command.List>
        </Command.Root>
      </Popover.Content>
    </Popover.Root>
  </div>
{/if}
<Field.FieldGroup class="grid gap-3 sm:grid-cols-2">
  <Field.Field class="min-w-0 gap-1.5">
    <Field.Label for={`${prefix}-id`}>模型 ID</Field.Label>
    <Input id={`${prefix}-id`} required maxlength={256} bind:value={model.modelId} oninput={event => suggest(event.currentTarget.value)} />
  </Field.Field>
  <Field.Field class="min-w-0 gap-1.5">
    <Field.Label for={`${prefix}-name`}>显示名称</Field.Label>
    <Input id={`${prefix}-name`} required maxlength={80} bind:value={model.name} oninput={() => nameEdited = true} />
  </Field.Field>
  <Field.Field class="min-w-0 gap-1.5">
    <Field.Label for={`${prefix}-brand`}>模型厂商</Field.Label>
    <Popover.Root bind:open={brandOpen}>
      <Popover.Trigger>
        {#snippet child({ props })}
          <Button {...props} id={`${prefix}-brand`} variant="outline" class="w-full justify-start">
            {#if brand}<img src={brand.logo} class="size-4" alt="" />{/if}
            <span class="truncate">{model.manufacturerName || "未指定厂商"}</span><ChevronDown class="ml-auto" />
          </Button>
        {/snippet}
      </Popover.Trigger>
      <Popover.Content align="start" class="w-[var(--bits-popover-anchor-width)] p-1">
        <Command.Root label="模型厂商">
          <Command.Input placeholder="搜索厂商" />
          <Command.List>
            <Command.Empty>未找到厂商</Command.Empty>
            <Command.Group>
              {#each brands as option (option.id)}
                <Command.Item value={option.id} keywords={[option.label]} onSelect={() => {
                  setBrand(option.id);
                  brandEdited = true;
                  brandOpen = false;
                }}><img src={option.logo} alt="" class="size-4" />{option.label}</Command.Item>
              {/each}
              <Command.Item value="未指定厂商" onSelect={() => {
                setBrand("");
                brandEdited = true;
                brandOpen = false;
              }}>未指定厂商</Command.Item>
            </Command.Group>
          </Command.List>
        </Command.Root>
      </Popover.Content>
    </Popover.Root>
  </Field.Field>
  <div class="grid min-w-0 grid-cols-2 gap-3">
    <Field.Field class="min-w-0 gap-1.5">
      <Field.Label for={`${prefix}-kind`}>模型类型</Field.Label>
      <Select.Root type="single" value={model.kind} onValueChange={changeKind}>
        <Select.Trigger id={`${prefix}-kind`} class="w-full">{kinds[model.kind]}</Select.Trigger>
        <Select.Content><Select.Group>
          {#each Object.entries(kinds) as [value, label]}<Select.Item {value}>{label}</Select.Item>{/each}
        </Select.Group></Select.Content>
      </Select.Root>
    </Field.Field>
    <Field.Field class="min-w-0 gap-1.5">
      <Field.Label for={`${prefix}-context`}>上下文 (Token)</Field.Label>
      <Input id={`${prefix}-context`} type="number" min="1" step="1" placeholder="未知"
        value={model.context || undefined} oninput={event => model.context = event.currentTarget.valueAsNumber || 0} />
    </Field.Field>
  </div>
</Field.FieldGroup>
<div class="flex flex-wrap items-center gap-2">
  <span class="text-sm">模型能力</span>
  <ToggleGroup.Root type="multiple" variant="card" spacing={1} size="xs" class="flex-wrap" aria-label="模型能力" bind:value={model.capabilities}>
    {#each Object.entries({text:"文本", image:"视觉", tools:"工具", reasoning:"推理", pdf:"文档", audio:"音频", video:"视频", structured:"结构化"}) as [value, label]}
      <ToggleGroup.Item {value}>{label}</ToggleGroup.Item>
    {/each}
  </ToggleGroup.Root>
</div>
