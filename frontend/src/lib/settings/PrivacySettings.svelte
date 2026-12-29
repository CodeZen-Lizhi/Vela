<script lang="ts">
  import { registerDraft } from "./dirty";
  import { VelaService } from "$lib/generated/mygo";
  import { Button } from "$lib/components/ui/button";
  import { Switch } from "$lib/components/ui/switch";
  import { Input } from "$lib/components/ui/input";
  import { Textarea } from "$lib/components/ui/textarea";
  import type { Snippet } from "svelte";
  import * as Tabs from "$lib/components/ui/tabs";
  import * as Collapsible from "$lib/components/ui/collapsible";
  import { ChevronRight, Trash2, Plus } from "@lucide/svelte";
  import Choice from "$lib/providers/Choice.svelte";
  import { errorMessage, type Notify } from "./sections";
  import { privacyGroups, privacyHits, privacyLabel } from "./privacy";

  /** 进入隐私分类才读取敏感设置，离开时清除本地测试样本。 */
  let { desktop, active, notify }: {
    /** 桌面可用标记、分类可见状态及操作反馈。 */
    desktop:boolean; active:boolean; notify:Notify;
  } = $props();
  /** 草稿与保存值均沿用桌面绑定。 */
  type Config = Awaited<ReturnType<typeof VelaService.privacyConfig>>;
  /** 未覆盖的内置规则默认脱敏。 */
  const actions = [{value:"mask",label:"脱敏"},{value:"block",label:"拦截"},{value:"off",label:"关闭"}];
  /** 路径模式仅用于用户名，其他类型按是否允许还原设置。 */
  const modes = [{value:"keep",label:"不还原"},{value:"restore",label:"自动还原"}];
  const userModes = [...modes,{value:"path",label:"仅路径还原"}];
  const pathDefaults = {USERNAME:"path",WORKDIR:"restore"};
  let draft = $state<Config>(), saved = $state("");
  let busy = $state(false), failure = $state(""), sample = $state("");
  let preview = $state<Awaited<ReturnType<typeof VelaService.previewPrivacy>>>();
  const changed = $derived(JSON.stringify(draft)!==saved);
  /** 摘要只列出已启用且执行脱敏的规则，关闭的分组保留草稿。 */
  const allowed = $derived.by(()=>{
    const c=draft;
    if (!c) return "无";
    const keys=privacyGroups.flatMap(g=>c[g.key]?Object.keys(g.labels):[]);
    if (c.words.some(word=>word.trim())) keys.push("TERM");
    const active=keys.filter(k=>c.actions[k]==="mask");
    active.push(...c.rules.filter(r=>r.action==="mask").map(r=>r.name));
    return active.filter(k=>c.toolRestore[k]==="restore" || c.toolRestore[k]==="path")
      .map(k=>privacyLabel(k)+(c.toolRestore[k]==="path"?"（仅路径）":"")).join("、") || "无";
  });
  /** 规则改名或删除时撤销旧名称的权限，避免后续同名规则继承。 */
  function removePermission(name:string) {
    if (!draft || Object.hasOwn(draft.actions,name)) return;
    delete draft.toolRestore[name];
  }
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
          enabled:false, toolRestore:{...pathDefaults}, restoreTools:false, secrets:true, personal:false, environment:false,
          ignoreCase:false, wholeWord:false, rules:[], words:[], allow:[], actions:{},
        };
        config.actions ??= {};
        config.rules ??= [];
        config.words ??= [];
        config.allow ??= [];
        for(const key of [...privacyGroups.flatMap(group=>Object.keys(group.labels)), "TERM"])
          config.actions[key] ??= "mask";
        // 旧版全量开关只迁移已有规则，不向未来新增的规则授予还原权限。
        config.toolRestore = config.restoreTools
          ? Object.fromEntries([...Object.keys(config.actions),...config.rules.map(rule=>rule.name)].map(key=>[key,"restore"]))
          : config.toolRestore ?? {};
        config.restoreTools=false;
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
  $effect(() => registerDraft(() => !!draft && changed));
</script>

{#snippet toolMode(key:string,title:string,action:string|undefined)}
  {#if (action??"mask")==="mask" && key}
    <Choice label={title+"工具还原"} options={key==="USERNAME"?userModes:modes} disabled={busy}
      bind:value={()=>draft!.toolRestore[key]??"keep",value=>draft!.toolRestore[key]=value}/>
  {:else}
    <span class="text-xs text-muted-foreground">{action==="block"?"不发送":action==="off"?"原样发送":"—"}</span>
  {/if}
{/snippet}

{#snippet disclosure(title:string)}
  <Collapsible.Trigger>
    {#snippet child({props})}
      <Button {...props} variant="ghost" size="sm" class="group">
        <ChevronRight class="transition-transform group-aria-expanded:rotate-90"/>{title}
      </Button>
    {/snippet}
  </Collapsible.Trigger>
{/snippet}

{#snippet customSection(title:string, content:Snippet)}
  <Collapsible.Root>
    <div class="px-3 py-2">{@render disclosure(title)}</div>
    <Collapsible.Content>
      <div class="px-6 pt-1 pb-5 @lg:pl-12">{@render content()}</div>
    </Collapsible.Content>
  </Collapsible.Root>
{/snippet}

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
      <span><strong>工具参数还原</strong><small>新配置默认只还原工作目录和主目录路径中的用户名。快捷操作会重置所有类型的还原选项，不改变发送规则。</small>
      <small>联网工具也可能收到原值。当前允许还原　{allowed}{!draft.enabled?" · 请求脱敏未开启":changed?" · 尚未保存":""}</small></span>
      <div class="flex gap-2 shrink-0">
        <Button variant="outline" size="sm" disabled={busy} onclick={()=>draft!.toolRestore={}}>均不还原</Button>
        <Button variant="outline" size="sm" disabled={busy} onclick={()=>draft!.toolRestore={...pathDefaults}}>仅还原路径</Button>
      </div>
    </div>
    <div class="setting-row">
      <span><strong>内存映射</strong><small>退出应用或清空后，旧会话中的占位符可能无法还原。</small></span>
      <Button variant="outline" disabled={!desktop||busy} onclick={()=>run("clear")}>清空映射</Button>
    </div>
  </section>
  <Tabs.Root value="builtins" class="gap-4">
    <Tabs.List aria-label="隐私保护分类">
      <Tabs.Trigger value="builtins">保护规则</Tabs.Trigger>
      <Tabs.Trigger value="custom">自定义规则</Tabs.Trigger>
      <Tabs.Trigger value="test">脱敏测试</Tabs.Trigger>
    </Tabs.List>
    <Tabs.Content value="builtins" class="settings-card divide-y @container">
      {#each privacyGroups as group}
        <Collapsible.Root>
          <div class="flex items-center justify-between pl-3 pr-6 py-2">
            {@render disclosure(group.title)}
            <Switch aria-label={group.title} disabled={busy} bind:checked={draft[group.key]}/>
          </div>
          <Collapsible.Content>
            <div class="px-4 @xl:pl-12 @xl:pr-6 pb-4">
              {#if !draft[group.key]}<p class="text-xs text-muted-foreground mb-3">此类保护已关闭，开启后按下方规则处理。</p>{/if}
              <div class="grid grid-cols-[1fr_6rem_8rem] gap-3 text-xs text-muted-foreground py-2">
                <span>信息类型</span><span>发送给 AI</span><span>工具执行时</span>
              </div>
              {#each Object.entries(group.labels) as [key,title]}
                <div class="grid grid-cols-[1fr_6rem_8rem] gap-3 items-center border-t py-2 text-sm">
                  <span>{title}</span>
                  <Choice label={title+"处理方式"} options={actions} disabled={busy} bind:value={()=>draft!.actions[key]??"mask", value=>draft!.actions[key]=value}/>
                  {@render toolMode(key,title,draft.actions[key])}
                </div>
              {/each}
              {#if group.key==="environment"}
                <p class="text-xs text-muted-foreground mt-2">仅路径还原只用于主目录中的用户名。保留路径代号可能导致工具找不到文件。</p>
              {/if}
            </div>
          </Collapsible.Content>
        </Collapsible.Root>
      {/each}
    </Tabs.Content>
    <Tabs.Content value="custom">
      <section class="settings-card divide-y @container">
        {#snippet words()}
          <Textarea variant="outline" aria-label="脱敏词" placeholder="人名、项目代号或主机名，每行一个" autocomplete="off" spellcheck={false} disabled={busy}
            value={draft!.words.join("\n")} oninput={e=>draft!.words=e.currentTarget.value.split("\n")}/>
          <div class="flex items-center flex-wrap gap-6 mt-3 text-sm">
            <span class="flex items-center gap-2"><Switch aria-label="忽略大小写" disabled={busy} bind:checked={draft!.ignoreCase}/>忽略大小写</span>
            <span class="flex items-center gap-2"><Switch aria-label="整词匹配" disabled={busy} bind:checked={draft!.wholeWord}/>整词匹配</span>
            <div class="w-24"><Choice label="脱敏词处理方式" options={actions} disabled={busy} bind:value={()=>draft!.actions.TERM??"mask", value=>draft!.actions.TERM=value}/></div>
            <div class="w-32">{@render toolMode("TERM","脱敏词",draft!.actions.TERM)}</div>
          </div>
        {/snippet}
        {@render customSection("自定义脱敏词", words)}
        {#snippet rules()}
          {#if draft!.rules.length}
            <div class="hidden @xl:grid grid-cols-[minmax(10rem,1fr)_2fr_6rem_7rem_2.25rem] gap-2 mb-2 text-xs text-muted-foreground">
              <span>规则名称</span><span>正则表达式</span><span>处理方式</span><span>工具执行时</span>
            </div>
          {/if}
          {#each draft!.rules as rule,i}
            <div class="grid grid-cols-[1fr_6rem_7rem_2.25rem] @xl:grid-cols-[minmax(10rem,1fr)_2fr_6rem_7rem_2.25rem] gap-2 mb-3">
              <Input aria-label="规则名称" placeholder="如 EMPLOYEE_ID" disabled={busy} bind:value={()=>rule.name,value=>{removePermission(rule.name);rule.name=value}}/>
              <Input aria-label="正则表达式" class="col-span-full row-start-2 @xl:col-auto @xl:row-auto" placeholder={'如 EMP-\\d{6}'} autocomplete="off" spellcheck={false} disabled={busy} bind:value={rule.pattern}/>
              <Choice label="规则动作" options={actions} disabled={busy} bind:value={rule.action}/>
              {@render toolMode(rule.name,rule.name,rule.action)}
              <Button aria-label="删除规则" size="icon-sm" variant="ghost" disabled={busy} onclick={()=>{removePermission(rule.name);draft!.rules.splice(i,1)}}><Trash2/></Button>
            </div>
          {/each}
          <p class="text-xs text-muted-foreground mb-3">名称以大写字母开头，只能用大写字母、数字和下划线，最多 24 位。表达式含捕获组时只替换第一组。</p>
          <Button variant="outline" size="sm" disabled={busy} onclick={()=>draft!.rules.push({name:"",pattern:"",action:"mask"})}><Plus/>添加规则</Button>
        {/snippet}
        {@render customSection("自定义正则表达式", rules)}
        {#snippet allow()}
          <Textarea variant="outline" aria-label="白名单" placeholder="允许原样发送的完整值，每行一个" autocomplete="off" spellcheck={false} disabled={busy}
            value={draft!.allow.join("\n")} oninput={e=>draft!.allow=e.currentTarget.value.split("\n")}/>
        {/snippet}
        {@render customSection("白名单", allow)}
      </section>
    </Tabs.Content>
    <Tabs.Content value="test" class="settings-card">
      <div class="settings-heading">
        <div><h2>脱敏测试</h2><p>按当前草稿模拟开启脱敏。假设 AI 原样返回代号，不执行工具，不发送或保存测试内容。</p></div>
        <Button variant="outline" disabled={busy||!sample||!desktop} onclick={()=>run("test")}>测试脱敏</Button>
      </div>
      <div class="grid gap-3 px-6 pb-5">
        <div class="flex items-center justify-between"><strong class="text-sm">原始内容</strong>
          <Button variant="ghost" size="sm" disabled={busy} onclick={()=>sample="读取 C:\\Users\\小明\\商城系统\\config.json\n密码为 "+"DemoOnly42"}>填入路径和密码示例</Button>
        </div>
        <Textarea variant="outline" aria-label="测试原文" placeholder="输入文本或填入示例" spellcheck={false} autocomplete="off" disabled={busy} bind:value={sample}/>
        {#if !draft.environment}<p class="text-xs text-muted-foreground">环境信息保护已关闭，示例路径会原样发送。可在保护规则中开启后再测试。</p>{/if}
        {#if preview}
          <p role="status" class="text-xs">{preview.summary.blocked?"将拦截请求，不发送给 AI，也不调用工具。":" " }命中 {preview.summary.hits} 处　{privacyHits(preview.summary.kinds)}</p>
          {#if !preview.summary.blocked}
            {#each [["AI 看到的内容",preview.text],["本地工具拿到的内容",preview.toolText]] as [label,text]}
              <strong class="text-sm">{label}</strong>
              <pre class="rounded-md bg-muted p-3 text-sm whitespace-pre-wrap wrap-anywhere">{text}</pre>
            {/each}
          {/if}
        {/if}
      </div>
    </Tabs.Content>
  </Tabs.Root>
{:else if !failure}
  <p role="status">正在读取隐私设置…</p>
{/if}
{#if failure}
  <p role="alert" class="text-destructive text-sm">{failure}
    {#if !draft}<Button variant="ghost" onclick={()=>run("load")}>重试</Button>{/if}
  </p>
{/if}
