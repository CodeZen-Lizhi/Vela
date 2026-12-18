<script lang="ts">
  import { tick, onMount } from "svelte";
  import { ChevronDown, ChevronLeft, ChevronRight, Eye, EyeOff, Copy, ArrowUp, ArrowDown } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button";
  import { VelaService, type PrivacyTrace, type RecordsRecord } from "$lib/generated/mygo";
  import { privacyLabel } from "$lib/settings/privacy";
  import { errorMessage } from "$lib/settings/sections";
  import { number, date, recordTarget } from "./display";
  import { navigation, categories, category, type Location } from "./privacyNavigation";

  /** 返回列表时卸载详情，原值不进入列表缓存。 */
  let { record, onBack }: { record: RecordsRecord; onBack: () => void } = $props();
  const blocked = $derived(record.privacy?.blocked);
  const types = $derived(Object.entries(record.privacy?.kinds ?? {}).sort((a,b) => b[1]-a[1]));
  let trace = $state.raw<PrivacyTrace>();
  let error = $state("");
  let diff = $state(false);
  let current = $state.raw<Location>();
  /** 悬停只预览同一位置，不切换已揭示的值。 */
  let preview = $state.raw<Location>();
  /** 复制结果与原值失效提示分别显示。 */
  let feedback = $state("");
  let expanded = $state("");
  let open = $state(-1);
  let original = $state("");
  let note = $state("");
  let busy = $state(false);
  let version = 0;
  const nav = $derived(navigation(trace?.comparisons ?? []));
  const positions = $derived(current ? nav.kinds.get(current.kind)?.get(current.key) ?? [] : []);
  const offset = $derived(current ? positions.indexOf(current) : -1);

  /** 位置变化或退出后丢弃在途原值响应。 */
  function hide() {
    version++;
    original = note = feedback = "";
    busy = false;
  }

  /** 对照两侧共用命中位置。只在切换位置时清除原值和在途请求。 */
  async function locate(hit: Location | undefined, before = blocked, flash = false) {
    if (current !== hit) {
      hide();
      preview = undefined;
    }
    current = hit;
    open = hit?.index ?? -1;
    expanded = hit?.kind ?? "";
    if (!hit) return;
    if (before && !blocked) diff = true;
    await tick();
    if (hit !== current) return;
    const target = document.getElementById(before ? "privacy-before" : "privacy-after");
    target?.scrollIntoView({ block: "nearest", inline: "nearest" });
    if (flash && !matchMedia("(prefers-reduced-motion: reduce)").matches) {
      target?.animate([{ boxShadow: "0 0 0 5px var(--ring)" }, { boxShadow: "none" }], 650);
    }
  }

  /** 仅由显式复制操作调用，反馈不包含敏感文本。 */
  async function copy(value: string) {
    const request = version;
    try {
      await VelaService.copyText(value);
      if (request === version) feedback = "已复制";
    } catch {
      if (request === version) feedback = "复制失败，请重试";
    }
  }

  /** 仅在底部操作区获得焦点时按同一代号逐处跳转。 */
  function navigate(event: KeyboardEvent) {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return;
    event.preventDefault();
    const hit = positions[offset + (event.key === "ArrowUp" ? -1 : 1)];
    if (hit) void locate(hit);
  }

  /** 只请求当前记录，读取失败时允许重试。 */
  async function load() {
    error = "";
    try {
      const request = ++version;
      const result = await VelaService.privacyTrace(record.id);
      if (request !== version) return;
      trace = result;
      void locate(nav.preferred);
    } catch (cause) {
      error = errorMessage(cause);
    }
  }

  onMount(() => {
    void load();
    return hide;
  });

  /** 接口按消息返回，组件仅保留用户选中的一处。 */
  async function reveal(hit: Location) {
    if (original) return hide();
    const request = ++version;
    busy = true;
    note = "";
    try {
      const result = await VelaService.revealPrivacyComparison(record.id, hit.index);
      if (request !== version) return;
      original = result.values[hit.ordinal] ?? "";
      if (original) void locate(hit, true, true);
      else note = "本机会话已清理此原值，无法查看。";
    } catch (cause) {
      if (request === version) note = errorMessage(cause);
    } finally {
      if (request === version) busy = false;
    }
  }
</script>

<header class="top">
  <Button variant="ghost" size="sm" onclick={onBack}><ChevronLeft />脱敏记录</Button>
  <h1>{record.modelName || record.model || record.modelId || "未知模型"}</h1>
  {#if !blocked}<span>{recordTarget(record).providerName}</span>{/if}
  <span>{date(record.startedAt,"day")} {date(record.startedAt)}</span>
  <strong class:blocked>{blocked ? "已拦截，未发送" : "已脱敏"}</strong>
</header>

{#if error}
  <p role="alert">{error} <Button variant="outline" size="sm" onclick={load}>重试</Button></p>
{:else if !trace}
  <p role="status">正在读取消息对照…</p>
{:else}
  <section class="inspection" class:summary={!nav.count} aria-label="脱敏详情">
    <aside>
      <h2>识别内容</h2>
      {#each categories as group}
        {@const entries = types.filter(([kind]) => category(kind) === group.key)}
        {#if entries.length}
          <h3>{group.title}</h3>
          {#each entries as [kind, total]}
            {@const values = nav.kinds.get(kind)}
            {#if values?.size}
              <Button variant="subnavigation" size="subnavigation" class="w-full"
                aria-current={current?.kind === kind ? "page" : undefined}
                aria-expanded={expanded === kind}
                onclick={() => {
                  if (expanded === kind) expanded = "";
                  else void locate(values.values().next().value?.[0]);
                }}>
                {#if expanded === kind}<ChevronDown />{:else}<ChevronRight />{/if}
                <span class="name">{privacyLabel(kind)}</span>{values.size} 个
              </Button>
              {#if expanded === kind}
                <div class="children">
                  {#each [...values] as [key, hits], i}
                    <Button variant="navigation" size="subnavigation" class="w-full"
                      aria-current={current?.key === key && current.kind === kind ? "page" : undefined}
                      onclick={() => locate(hits[0])}>
                      <span class="name">{privacyLabel(kind)} {i+1}</span>{number(hits.length)} 处
                    </Button>
                  {/each}
                </div>
              {/if}
            {:else}
              <div class="stat"><span>{privacyLabel(kind)}</span>{number(total)} 次{nav.count ? " · 无对照" : ""}</div>
            {/if}
          {/each}
        {/if}
      {/each}
      {#if !nav.count}
        <p class="notice">{trace.state === "expired" ? "消息对照已随正文清理。" : trace.state === "unavailable" ? "当前无法读取消息对照。" : "此记录未保存消息对照，仅可查看识别统计。"}</p>
        {#if trace.state === "unavailable"}<Button variant="outline" size="xs" onclick={load}>重试</Button>{/if}
      {/if}
    </aside>
    {#if nav.count}
      <section class="viewer" aria-label="消息内容">
        <div class="toolbar">
          <h2>消息内容</h2>
          {#if !blocked}
            {#each [false,true] as compare}
              <Button size="xs" variant={diff === compare ? "secondary" : "ghost"}
                aria-pressed={diff === compare} onclick={() => { if (diff !== compare) hide(); diff = compare; void locate(current); }}>
                {compare ? "修改对照" : "脱敏后"}
              </Button>
            {/each}
          {/if}
        </div>
        {#if trace.truncated || nav.count < (record.privacy?.hits ?? 0)}
          <p class="notice">{trace.truncated ? "对照已截断。" : ""}仅可定位已保存的 {number(nav.count)} 处正文命中。</p>
        {/if}
        <div class="messages">
          {#each nav.messages as message}
            {#if message.ordinal}
              <div class="message">
                <Button variant="ghost" size="disclosure" aria-expanded={open === message.index}
                  onclick={() => locate(open === message.index ? undefined : message.parts.find(part => part.hit)?.hit)}>
                  {#if open === message.index}<ChevronDown />{:else}<ChevronRight />{/if}
                  <span class="name">{message.label} · {message.field}</span>{message.ordinal} 处
                </Button>
                {#if message.index === open}
                  {#each blocked ? [true] : diff ? [true,false] : [false] as masked}
                    <div class="body" class:removed={diff && masked} class:added={diff && !masked}>
                      {#if diff}<b>{masked ? "−　脱敏前" : "＋　脱敏后"}</b>{/if}
                      <p>{#each message.parts as part}{@const hit = part.hit}{#if hit}<mark
                        id={hit === current ? (masked ? "privacy-before" : "privacy-after") : undefined}
                        class:preview={preview === hit}>
                        <Button variant="metric" size="table-inline" class="max-w-full whitespace-pre-wrap break-anywhere text-left"
                          aria-pressed={hit === current}
                          onpointerenter={() => preview = hit} onpointerleave={() => preview = undefined}
                          onclick={() => locate(hit, masked)}>
                          {masked ? (hit === current && original || "***") : hit.alias}
                        </Button>
                      </mark>{:else}{part.text}{/if}{/each}</p>
                    </div>
                  {/each}
                {/if}
              </div>
            {/if}
          {/each}
        </div>
        {#if current}
          {@const selected = current}
          <section class="selection" aria-label="当前命中详情">
            <div class="toolbar">
              <h2>{privacyLabel(selected.kind)}</h2>
              <span>{offset+1} / {positions.length}</span>
              <Button onkeydown={navigate} variant="ghost" size="icon-sm" aria-label="上一处" disabled={offset <= 0} onclick={() => locate(positions[offset-1])}><ArrowUp /></Button>
              <Button onkeydown={navigate} variant="ghost" size="icon-sm" aria-label="下一处" disabled={offset+1 >= positions.length} onclick={() => locate(positions[offset+1])}><ArrowDown /></Button>
            </div>
            <div class="value"><span>原始内容</span><Button onkeydown={navigate} variant="metric" size="table-inline" class="max-w-full" title="定位原始内容" onclick={() => locate(selected, true, true)}><code>{original || "***"}</code></Button>
              {#if original}
                <Button onkeydown={navigate} variant="ghost" size="icon-sm" aria-label="复制原值" onclick={() => copy(original)}><Copy /></Button>
              {/if}
              <Button onkeydown={navigate} variant="text" size="table-inline" disabled={busy} onclick={() => reveal(selected)}>
                {#if original}<EyeOff />隐藏原值{:else}<Eye />{busy ? "读取中" : "显示原值"}{/if}
              </Button>
            </div>
            {#if note}<p role="status">{note}</p>{/if}
            {#if !blocked}
              <div class="value"><span>替换代号</span>
                <Button onkeydown={navigate} variant="metric" size="table-inline" class="max-w-full" title="定位替换代号" onclick={() => locate(selected, false, true)}><code>{selected.alias}</code></Button>
                <Button onkeydown={navigate} variant="ghost" size="icon-sm" aria-label="复制替换代号" onclick={() => copy(selected.alias)}><Copy /></Button>
              </div>
            {/if}
            {#if feedback}<p role="status">{feedback}</p>{/if}
          </section>
        {/if}
      </section>
    {/if}
  </section>
  <footer>
    {types.length} 类敏感信息
    {#if record.privacy?.distinct} · {number(record.privacy.distinct)} 个不同值{/if}
    · 累计{blocked ? "命中" : "替换"} {number(record.privacy?.hits ?? 0)} 次
  </footer>
{/if}

<style>
  .top, .toolbar, .value, .stat {
    display: flex;
    align-items: center;
    gap: 10px;
  }
  .top, footer, .notice, h3, .toolbar, .value, .stat {
    color: var(--muted-foreground);
    font-size: 12px;
  }
  .top { flex-wrap: wrap; }
  .top strong { margin-left: auto; color: var(--positive); }
  .top .blocked, [role="alert"] { color: var(--destructive); }
  h1, h2 { color: var(--foreground); font-weight: 600; }
  h1 { font-size: 17px; overflow-wrap: anywhere; }
  h2 { font-size: 14px; margin-right: auto; }
  .inspection {
    flex: 1;
    min-height: 0;
    display: grid;
    grid-template-columns: clamp(190px, 24%, 280px) minmax(0, 1fr);
    grid-template-rows: minmax(0, 1fr);
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--card);
    overflow: hidden;
  }
  .summary { display: block; overflow: auto; }
  .summary aside { max-width: 720px; border: 0; }
  aside { overflow: auto; padding: 18px 14px; border-right: 1px solid var(--border); }
  aside h2, h3 { padding-inline: 9px; }
  h3 { margin: 20px 0 6px; }
  .stat { justify-content: space-between; padding: 7px 9px; }
  .stat span { color: var(--foreground); font-size: 13px; }
  .children { margin: 3px 0 5px 16px; padding-left: 6px; border-left: 1px solid var(--border); }
  .name { flex: 1; overflow: hidden; text-overflow: ellipsis; text-align: left; }
  .viewer { display: flex; flex-direction: column; min-width: 0; }
  .toolbar { padding: 13px 18px; gap: 4px; }
  .messages { flex: 1; overflow: auto; border-top: 1px solid var(--border); }
  .message { border-bottom: 1px solid var(--border); }
  .body { margin: 0 16px 12px; padding: 12px; background: var(--muted); border-radius: 7px; }
  .body p { min-width: 0; white-space: pre-wrap; overflow-wrap: anywhere; font-size: 13px; line-height: 2; }
  .body b { display: block; margin-bottom: 6px; font-size: 12px; color: var(--positive); }
  .removed b { color: var(--destructive); }
  .removed { background: color-mix(in srgb, var(--destructive) 5%, var(--card)); }
  .added { background: color-mix(in srgb, var(--positive) 6%, var(--card)); }
  mark { display: inline-flex; max-width: 100%; background: color-mix(in srgb, var(--foreground) 5%, transparent); padding: 0 3px; border-radius: 4px; }
  mark[id], mark.preview { background: var(--accent); outline: 1px solid var(--primary); }
  mark.preview { box-shadow: 0 0 0 3px color-mix(in srgb, var(--primary) 15%, transparent); }
  .selection { padding: 10px 18px 16px; border-top: 1px solid var(--border); max-height: 42%; overflow: auto; }
  .selection .toolbar { padding: 0; }
  .value { margin-top: 6px; flex-wrap: wrap; }
  code { color: var(--primary); background: var(--accent); padding: 2px 5px; border-radius: 4px; text-align: left; overflow-wrap: anywhere; white-space: pre-wrap; }
  .notice { padding: 0 18px 12px; }
  aside .notice { margin-top: 18px; border-top: 1px solid var(--border); padding: 16px 9px; }
  footer { font-variant-numeric: tabular-nums; }
  @container workspace (max-width: 640px) {
    .inspection { grid-template-columns: 1fr; grid-template-rows: 28% minmax(0, 1fr); }
    aside { border-right: 0; border-bottom: 1px solid var(--border); }
  }
</style>
