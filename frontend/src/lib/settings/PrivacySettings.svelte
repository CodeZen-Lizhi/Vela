<script lang="ts">
  import { VelaService } from "$lib/generated/mygo";
  import { Button } from "$lib/components/ui/button";
  import { Switch } from "$lib/components/ui/switch";
  import { Input } from "$lib/components/ui/input";
  import { Textarea } from "$lib/components/ui/textarea";
  import * as Accordion from "$lib/components/ui/accordion";
  import * as Collapsible from "$lib/components/ui/collapsible";
  import { ChevronDown, Trash2, Plus } from "@lucide/svelte";
  import Choice from "$lib/providers/Choice.svelte";
  import { errorMessage, type Notify } from "./sections";
  import { privacyGroups, privacyHits } from "./privacy";

  /** 进入隐私分类才读取敏感设置，离开时清除本地测试样本。 */
  let { desktop, active, notify }: {
    /** 桌面可用标记、分类可见状态及操作反馈。 */
    desktop:boolean; active:boolean; notify:Notify;
  } = $props();
  /** 草稿与保存值均沿用桌面绑定。 */
  type Config = Awaited<ReturnType<typeof VelaService.privacyConfig>>;
  /** 未覆盖的内置规则默认脱敏。 */
  const actions = [{value:"mask",label:"脱敏"},{value:"block",label:"拦截"},{value:"off",label:"关闭"}];
  let draft = $state<Config>(), saved = $state("");
  let busy = $state(false), failure = $state(""), sample = $state("");
  let preview = $state<Awaited<ReturnType<typeof VelaService.previewPrivacy>>>();
  const changed = $derived(JSON.stringify(draft)!==saved);
  let started = false;

  $effect(()=>{
    if (!active) { sample=""; preview=undefined; return; }
    if (!started) { started=true; void run("load"); }
  });
  $effect(()=>{
    JSON.stringify(draft);
    sample;
    preview=undefined;
  });

  /** 预览采用当前草稿并与保存互斥，清空映射不触碰草稿。 */
  async function run(action:"load"|"save"|"test"|"clear") {
    busy=true;
    failure="";
    try {
      if(action==="load") {
        const config:Config = desktop ? await VelaService.privacyConfig() : {
          enabled:false, restoreTools:false, secrets:true, personal:false, environment:false,
          ignoreCase:false, wholeWord:false, rules:[], words:[], allow:[], actions:{},
        };
        config.actions ??= {};
        config.rules ??= [];
        config.words ??= [];
        config.allow ??= [];
        for(const key of [...privacyGroups.flatMap(group=>Object.keys(group.labels)), "TERM"])
          config.actions[key] ??= "mask";
        saved=JSON.stringify(config);
        draft=config;
      } else if(action==="clear") {
        await VelaService.clearPrivacy();
        notify("已清空脱敏映射");
      } else if(draft && action==="test") {
        const result = await VelaService.previewPrivacy($state.snapshot(draft),sample);
        if(active && sample) preview=result;
      } else if(draft) {
        const next=$state.snapshot(draft);
        await VelaService.savePrivacy(next);
        saved=JSON.stringify(next);
        notify("已保存隐私设置");
      }
    } catch(error) { failure=errorMessage(error); notify(failure); }
    finally { busy=false; }
  }
</script>

{#if draft}
  <section class="settings-card">
    <div class="settings-heading">
      <div><h2>隐私保护</h2><p>保护 Chat、Responses（含 WebSocket 和压缩）、Claude、Gemini 对话及相关计数请求中的文本。图片、附件和其他接口不在范围内。</p></div>
      <div class="flex gap-2 shrink-0">
        <Button variant="outline" disabled={busy||!changed} onclick={()=>{draft=JSON.parse(saved); failure="";}}>取消</Button>
        <Button disabled={busy||!desktop||!changed} onclick={()=>run("save")}>保存设置</Button>
      </div>
    </div>
    <div class="setting-row border-t">
      <span><strong>请求脱敏</strong><small>在本机替换命中的敏感值，普通回复自动还原。保存后对新请求生效。</small></span>
      <Switch aria-label="请求脱敏" disabled={busy} bind:checked={draft.enabled}/>
    </div>
    <div class="setting-row">
      <span><strong>工具调用参数自动还原</strong><small>开启后，工具执行命令、写文件或联网时可能使用真实凭据。关闭时保留占位符。</small></span>
      <Switch aria-label="工具调用参数自动还原" disabled={busy||!draft.enabled} bind:checked={draft.restoreTools}/>
    </div>
    <div class="setting-row">
      <span><strong>内存映射</strong><small>退出应用或清空后，旧会话中的占位符可能无法还原。</small></span>
      <Button variant="outline" disabled={!desktop||busy} onclick={()=>run("clear")}>清空映射</Button>
    </div>
  </section>
  <section class="settings-card divide-y">
    {#each privacyGroups as group}
      <Collapsible.Root>
        <div class="setting-row">
          <div class="flex-1 min-w-0"><Collapsible.Trigger>
            {#snippet child({props})}
              <Button {...props} variant="ghost" size="disclosure">{group.title}<ChevronDown/></Button>
            {/snippet}
          </Collapsible.Trigger></div>
          <Switch aria-label={group.title} disabled={busy} bind:checked={draft[group.key]}/>
        </div>
        <Collapsible.Content>
          <div class="px-6 pb-4 grid gap-3 grid-cols-[repeat(auto-fit,minmax(205px,1fr))]">
            {#each Object.entries(group.labels) as [key,title]}
              <div class="flex items-center justify-between gap-2 text-xs">{title}
                <div class="w-24"><Choice label={title+"处理方式"} options={actions} disabled={busy} bind:value={()=>draft!.actions[key]??"mask", value=>draft!.actions[key]=value}/></div>
              </div>
            {/each}
          </div>
        </Collapsible.Content>
      </Collapsible.Root>
    {/each}
  </section>
  <section class="settings-card px-6">
    <Accordion.Root type="multiple">
      <Accordion.Item value="words">
        <Accordion.Trigger>自定义脱敏词</Accordion.Trigger>
        <Accordion.Content>
          <Textarea variant="outline" aria-label="脱敏词" placeholder="人名、项目代号或主机名，每行一个" autocomplete="off" spellcheck={false} disabled={busy}
            value={draft.words.join("\n")} oninput={e=>draft!.words=e.currentTarget.value.split("\n")}/>
          <div class="flex items-center flex-wrap gap-4 mt-3 text-xs">
            <Switch aria-label="忽略大小写" disabled={busy} bind:checked={draft.ignoreCase}/>忽略大小写
            <Switch aria-label="整词匹配" disabled={busy} bind:checked={draft.wholeWord}/>整词匹配
            <div class="w-24"><Choice label="脱敏词处理方式" options={actions} disabled={busy} bind:value={()=>draft!.actions.TERM??"mask", value=>draft!.actions.TERM=value}/></div>
          </div>
        </Accordion.Content>
      </Accordion.Item>
      <Accordion.Item value="rules">
        <Accordion.Trigger>自定义正则表达式</Accordion.Trigger>
        <Accordion.Content>
          <p class="text-muted-foreground text-xs mb-3">名称使用大写字母、数字和下划线，以字母开头，最多 24 位。有捕获组时替换第一组。</p>
          {#each draft.rules as rule,i}
            <div class="grid grid-cols-[1fr_2fr_5rem_auto] gap-2 mb-2">
              <Input aria-label="规则名称" placeholder="名称" disabled={busy} bind:value={rule.name}/>
              <Input aria-label="正则表达式" placeholder="表达式" autocomplete="off" spellcheck={false} disabled={busy} bind:value={rule.pattern}/>
              <Choice label="规则动作" options={actions} disabled={busy} bind:value={rule.action}/>
              <Button aria-label="删除规则" size="icon-sm" variant="ghost" disabled={busy} onclick={()=>draft!.rules.splice(i,1)}><Trash2/></Button>
            </div>
          {/each}
          <Button variant="outline" size="sm" disabled={busy} onclick={()=>draft!.rules.push({name:"",pattern:"",action:"mask"})}><Plus/>添加规则</Button>
        </Accordion.Content>
      </Accordion.Item>
      <Accordion.Item value="allow">
        <Accordion.Trigger>白名单</Accordion.Trigger>
        <Accordion.Content>
          <Textarea variant="outline" aria-label="白名单" placeholder="允许原样发送的完整值，每行一个" autocomplete="off" spellcheck={false} disabled={busy}
            value={draft.allow.join("\n")} oninput={e=>draft!.allow=e.currentTarget.value.split("\n")}/>
        </Accordion.Content>
      </Accordion.Item>
    </Accordion.Root>
  </section>
  <section class="settings-card">
    <div class="settings-heading">
      <div><h2>脱敏测试</h2><p>按当前草稿模拟开启脱敏，测试文本不保存、不发送给上游。</p></div>
      <Button variant="outline" disabled={busy||!sample||!desktop} onclick={()=>run("test")}>测试脱敏</Button>
    </div>
    <div class="grid grid-cols-2 gap-3 px-6 pb-5">
      <Textarea variant="outline" aria-label="测试原文" placeholder="输入测试原文" spellcheck={false} autocomplete="off" disabled={busy} bind:value={sample}/>
      <Textarea variant="outline" aria-label="脱敏结果" placeholder="脱敏结果" readonly value={preview?.text??""}/>
      {#if preview}
        <p role="status" class="col-span-2 text-xs">{preview.summary.blocked?"将拦截 · ":""}命中 {preview.summary.hits} 处　{privacyHits(preview.summary.kinds)}</p>
      {/if}
    </div>
  </section>
{:else if !failure}
  <p role="status">正在读取隐私设置…</p>
{/if}
{#if failure}
  <p role="alert" class="text-destructive text-sm">{failure}
    {#if !draft}<Button variant="ghost" onclick={()=>run("load")}>重试</Button>{/if}
  </p>
{/if}
