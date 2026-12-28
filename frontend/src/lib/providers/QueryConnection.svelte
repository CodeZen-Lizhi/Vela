<script lang="ts">
  import { onDestroy } from "svelte";
  import { Check, Terminal } from "@lucide/svelte";
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import { Button } from "$lib/components/ui/button";
  import { Input } from "$lib/components/ui/input";
  import { Textarea } from "$lib/components/ui/textarea";
  import * as Field from "$lib/components/ui/field";
  import { VelaService, type QueryConfig } from "$lib/generated/mygo";
  import Choice from "./Choice.svelte";
  import { defaultQueryConfig } from "./query-defaults";

  /** 查询连接只维护草稿；Key 独立覆盖连接只允许 Sub2API。 */
  let { value = $bindable(defaultQueryConfig()), forKey = false, scrollable = false }: {
    /** 可双向绑定的连接草稿，秘密掩码仅作占位。 */
    value?: QueryConfig;
    /** 当前连接是否专属于一把上游 Key（仅支持 Sub2API）。 */
    forKey?: boolean;
    /** 账户弹窗固定左右区域，仅配置区独立滚动；Key 编辑器沿用自身滚动容器。 */
    scrollable?: boolean;
  } = $props();
  /** 切换方式时仅将右侧配置滚动区复位，左侧选择位置不变。 */
  let fields: HTMLDivElement | undefined = $state();
  /** 多个编辑器共存时保持标签与控件身份唯一。 */
  const id = $props.id();
  /** 在 Sub2API 站点控制台读取 Refresh Token 的快捷命令。 */
  const refreshTokenCommand = "localStorage.getItem('refresh_token')";
  /** 快捷命令复制状态只服务当前连接表单。 */
  let commandCopied = $state(false);
  let commandError = $state("");
  let commandTimer: ReturnType<typeof setTimeout> | undefined;
  /** 账户默认连接提供 Sub2API（默认）与自定义 API（仅查余额）。 */
  type MethodOption = { value: string; title: string; description: string };
  const accountMethods: MethodOption[] = [
    { value: "sub2api", title: "Sub2API", description: "使用站点 Refresh Token，支持余额与 Key 信息同步" },
    { value: "custom", title: "自定义 API", description: "仅查询账户余额" },
  ];
  /** Key 高级独立覆盖只允许 Sub2API。 */
  const keyMethods: MethodOption[] = [{ value: "sub2api", title: "Sub2API", description: "使用站点 Refresh Token，支持 Key 信息同步" }];

  /** 切换方式时清理无关字段草稿并复位右侧滚动，避免沿用旧认证。 */
  function selectMode(mode: string): void {
    if (value.mode === mode) return;
    if (scrollable && fields) fields.scrollTop = 0;
    clearTimeout(commandTimer);
    commandCopied = false;
    commandError = "";
    value = {
      ...defaultQueryConfig(value.baseUrl),
      mode,
      url: mode === "custom" ? value.url : "",
      currency: "USD",
      refreshToken: "",
    };
  }

  /** 仅把快捷命令写入系统剪贴板，不在界面展开命令或操作教程。 */
  async function copyRefreshTokenCommand(): Promise<void> {
    clearTimeout(commandTimer);
    commandError = "";
    try {
      await VelaService.copyText(refreshTokenCommand);
      commandCopied = true;
      commandTimer = setTimeout(() => { commandCopied = false; }, 1800);
    } catch (cause) {
      commandCopied = false;
      commandError = `复制失败：${String(cause)}`;
    }
  }

  onDestroy(() => clearTimeout(commandTimer));
</script>

<div class="connection-layout" class:scrollable>
  <Field.Set class="method-section">
    <Field.Legend>接入方式</Field.Legend>
    <Field.Description>{forKey ? "Key 独立连接仅支持 Sub2API。" : "自定义 API 仅查余额；Sub2API 可同步余额与 Key 信息。"}</Field.Description>
    <ToggleGroup.Root type="single" value={value.mode || "sub2api"} onValueChange={(next) => { if (next) selectMode(next); }} variant="card" size="choice" spacing={2} orientation="vertical" class="methods w-full" aria-label="查询接入方式">
      {#each (forKey ? keyMethods : accountMethods) as method}
        <ToggleGroup.Item value={method.value}>
          <span><strong>{method.title}</strong><small>{method.description}</small></span>
        </ToggleGroup.Item>
      {/each}
    </ToggleGroup.Root>
  </Field.Set>
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="connection-fields" bind:this={fields} role={scrollable ? "region" : undefined} aria-label={scrollable ? "账户连接配置" : undefined} tabindex={scrollable ? 0 : undefined}>
    {#if (value.mode || "sub2api") === "sub2api"}
      <Field.Group>
        <Field.Field><Field.Label for={`${id}-base`}>站点地址</Field.Label><Input id={`${id}-base`} type="url" bind:value={value.baseUrl} placeholder="https://api.example.com" /><Field.Description>留空使用供应商服务地址。</Field.Description></Field.Field>
        <Field.Field>
          <div class="field-label-row">
            <Field.Label for={`${id}-refresh`}>Refresh Token</Field.Label>
            <Button type="button" variant="text" size="inline" onclick={() => void copyRefreshTokenCommand()} aria-label="复制获取 Refresh Token 的命令">{#if commandCopied}<Check />已复制{:else}<Terminal />复制获取命令{/if}</Button>
          </div>
          <Input id={`${id}-refresh`} type="password" autocomplete="new-password" value={value.refreshToken === "***" ? "" : value.refreshToken} oninput={(event) => value.refreshToken = event.currentTarget.value} placeholder={value.refreshToken === "***" ? "***（已保存，留空保留）" : "填写 Refresh Token"} />
          <Field.Description>从 Sub2API 控制台获取；已保存的令牌不会回显，留空不替换。</Field.Description>
          <span class="sr-only" role="status">{commandCopied ? "已复制获取 Refresh Token 的命令" : ""}</span>
          {#if commandError}<p class="command-error" role="alert">{commandError}</p>{/if}
        </Field.Field>
      </Field.Group>
    {:else}
      <Field.Group>
        <Field.Field><Field.Label>请求方法</Field.Label><Choice bind:value={value.method} label="自定义请求方法" options={[{ value: "GET", label: "GET" }, { value: "POST", label: "POST" }]} /></Field.Field>
        <Field.Field><Field.Label for={`${id}-url`}>余额查询地址</Field.Label><Input id={`${id}-url`} type="url" bind:value={value.url} required placeholder="https://api.example.com/api/usage" /></Field.Field>
        <Field.Field><Field.Label for={`${id}-headers`}>请求头 JSON（可选）</Field.Label><Textarea id={`${id}-headers`} rows={3} spellcheck={false} autocomplete="off" value={value.headers === "***" ? "" : value.headers} oninput={(event) => value.headers = event.currentTarget.value} placeholder={value.headers === "***" ? "***（已保存，留空保留）" : '{"Accept":"application/json"}'} /><Field.Description>填写 JSON 字符串对象；已有请求头仅显示占位，留空保留。</Field.Description></Field.Field>
        {#if value.method === "POST"}
          <Field.Field><Field.Label for={`${id}-body`}>POST JSON 请求体（可选）</Field.Label><Textarea id={`${id}-body`} rows={3} spellcheck={false} autocomplete="off" value={value.body === "***" ? "" : value.body} oninput={(event) => value.body = event.currentTarget.value} placeholder={value.body === "***" ? "***（已保存，留空保留）" : "{}"} /><Field.Description>填写合法 JSON；GET 不发送请求体。</Field.Description></Field.Field>
        {/if}
        <Field.Field><Field.Label for={`${id}-balance`}>余额字段路径</Field.Label><Input id={`${id}-balance`} bind:value={value.balancePath} required placeholder="data.balance" /><Field.Description>仅支持对象成员点路径（如 data.balance）；响应中的其他字段一律忽略。</Field.Description></Field.Field>
        <Field.Field><Field.Label for={`${id}-currency`}>原币种</Field.Label><Input id={`${id}-currency`} bind:value={value.currency} placeholder="USD" /><Field.Description>默认 USD，按上游原币种显示，不自动换汇。</Field.Description></Field.Field>
      </Field.Group>
    {/if}
  </div>
</div>

<style>
  .connection-layout { display: grid; grid-template-columns: minmax(170px, .8fr) minmax(0, 1.4fr); gap: 20px; min-width: 0; }
  .connection-layout :global(.method-section), .connection-fields { min-width: 0; }
  :global(.methods) { display: flex; flex-direction: column; gap: 8px; }
  :global(.methods) strong, :global(.methods) small { display: block; }
  :global(.methods) small { margin-top: 4px; color: var(--muted-foreground); font-size: 12px; font-weight: 400; }
  .connection-fields { padding: 16px; border: 1px solid var(--border); border-radius: 10px; }
  .connection-layout.scrollable { flex: 1; min-height: 0; grid-template-rows: minmax(0, 1fr); overflow: hidden; }
  .scrollable :global(.method-section) { min-height: 0; overflow: auto; overscroll-behavior: contain; }
  .scrollable .connection-fields { min-height: 0; overflow: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
  .field-label-row { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
  .field-label-row :global(button) { color: var(--primary); }
  .command-error { color: var(--destructive); font-size: 12px; line-height: 1.6; }

  @media (max-width: 640px) { .connection-layout.scrollable { grid-template-rows: auto minmax(0, 1fr); } .connection-layout { grid-template-columns: minmax(0, 1fr); } :global(.methods) { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); } }
</style>
