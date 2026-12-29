<script lang="ts">
  import * as Sheet from "$lib/components/ui/sheet";
  import * as Alert from "$lib/components/ui/alert";
  import * as Empty from "$lib/components/ui/empty";
  import * as Table from "$lib/components/ui/table";
  import { Badge } from "$lib/components/ui/badge";
  import { mergeProps } from "bits-ui";
  import { Hint } from "$lib/components/ui/tooltip";
  import { onMount } from "svelte";
  import { isMyGo } from "mygo-runtime";
  import { Plus, RefreshCw, Search, SlidersHorizontal, Pencil, Wallet, Trash2, ExternalLink, ShieldAlert } from "@lucide/svelte";
  import PageHeader from "$lib/components/PageHeader.svelte";
  import * as ToggleGroup from "$lib/components/ui/toggle-group";
  import { Button } from "$lib/components/ui/button";
  import { Switch } from "$lib/components/ui/switch";
  import * as InputGroup from "$lib/components/ui/input-group";
  import * as Dialog from "$lib/components/ui/dialog";
  import { events, VelaService, type ProviderOverview, type Provider, type ProviderDefaults, type ProviderDraft, type DashboardModel, type DashboardAccount, type VerificationSnapshot, type DashboardQuery, type ProviderSyncFailure } from "$lib/generated/mygo";
  import Choice from "./Choice.svelte";
  import QueryStatusHint from "./QueryStatusHint.svelte";
  import ProviderForm from "./ProviderForm.svelte";
  import ProviderDetails from "./ProviderDetails.svelte";
  import AccountForm from "./AccountForm.svelte";
  import "./providers.css";
  import { tableLayout } from "$lib/list-layout/table-layout";
  import { providerColumns } from "$lib/list-layout/columns";
  /** 主页面维护列表快照；详情、表单草稿与账户查询各自保有生命周期。 */
  let {notify}: {notify:(message:string)=>void}=$props();
  let rows=$state<ProviderOverview[]>([]), defaults=$state<ProviderDefaults|null>(null);
  let accounts=$state<Record<string,DashboardAccount>>({}), relations=$state<Record<string,DashboardModel[]>>({}), rowErrors=$state<Record<string,string>>({});
  /** 验证摘要只读本地最新结果，不启动检测。 */
  let verification=$state<VerificationSnapshot|null>(null);
  /** 同步状态按 Key 身份保存；读取失败时不沿用另一把 Key 的结果。 */
  let keyQueries=$state<Record<string,DashboardQuery>>({});
  /** 首选 Key 可能在限流冷却到期时变化。 */
  let nextCooldownEnd=$state(0);
  /** 账户保存及首次读取期间锁定父弹窗关闭入口。 */
  let accountBusy=$state(false);
  let query=$state(""), status=$state("all"), modelFilter=$state("all");
  let loading=$state(true), busy=$state(false), refreshing=$state(false), error=$state("");
  /** 保存本次主动刷新失败项，供用户逐项查看对象、字段及原因。 */
  let refreshFailures=$state<ProviderSyncFailure[]>([]);
  /** 复用列表快照中的 Key 名称，不为每条失败记录额外请求详情。 */
  let keyNames=new Map<string,string>();
  let editorOpen=$state(false), editing=$state<Provider|null>(null), detailID=$state(""), accountProvider=$state<Provider|null>(null), deleting=$state<Provider|null>(null), formError=$state("");
  /** 余额在列表中的可见符号、数值和完整可访问说明。 */
  type BalanceDisplay = {
    /** 货币符号；未查询到余额时为空。 */
    symbol: string;
    /** 两位小数的金额；未知余额显示破折号。 */
    amount: string;
    /** 供辅助技术和悬停提示使用的完整币种及金额。 */
    label: string;
    /** 是否存在可展示的余额数值。 */
    available: boolean;
  };
  /** 全集名称决定重测身份，筛选、首选Key切换及后台状态刷新不重排列。 */
  const columnIdentity = $derived(JSON.stringify(rows.map(row => ({id: row.provider.id, name: row.provider.name})).sort((a,b) => a.id.localeCompare(b.id))));
  /** 当前详情取最新快照；删除后不会留下旧抽屉。 */
  const selected=$derived(rows.find((row)=>row.provider.id===detailID)?.provider??null);
  const modelOptions=$derived([{value:"all",label:"全部关联模型"},...Array.from(new Map(Object.values(relations).flat().map((model)=>[model.modelId,{value:model.modelId,label:model.name}])).values()).sort((left,right)=>left.label.localeCompare(right.label))]);
  const filtered=$derived(rows.filter((row)=>{
    const provider=row.provider, models=relations[provider.id]??[];
    return (status==="all"||status==="enabled"&&provider.enabled||status==="disabled"&&!provider.enabled)&&(modelFilter==="all"||models.some((model)=>model.modelId===modelFilter))&&`${provider.name} ${provider.website} ${models.map((model)=>`${model.name} ${model.modelName}`).join(" ")}`.toLowerCase().includes(query.toLowerCase());
  }));
  /** 不把 RPC 错误转换为空集合，失败时保留上一份有效快照。 */
  function message(cause:unknown):string{return cause instanceof Error?cause.message:String(cause);}
  /** 页面只允许一轮读取在途。重叠的变更合并到下一轮，完整读取包含健康概览。 */
  type RefreshScope="all"|"accounts"|"health"|"verification";
  let reading:Promise<void>|null=null, scheduled:Promise<void>|null=null;
  let stopped=false, pendingDashboard=false, pendingHealth=false, pendingVerification=false;

  /** 更新本地列表和关联数据，只有读取失败且仍存在的账户沿用上一次有效结果。 */
  async function readDashboard():Promise<void>{
    const data=await VelaService.providerDashboard();
    if(stopped)return;
    for(const id of Object.keys(data.accountErrors)){
      if(accounts[id])data.accounts[id]=accounts[id];
    }
    rows=data.snapshot.providers;
    defaults=data.snapshot.defaults;
    nextCooldownEnd=Date.parse(data.snapshot.nextCooldownEnd);
    accounts=data.accounts;
    relations=data.models;
    rowErrors=data.accountErrors;
    keyQueries=data.queries;
    keyNames=new Map(Object.values(data.keys).flatMap(keys=>keys.map(key=>[key.id,key.name] as const)));
    if(!modelOptions.some(option=>option.value===modelFilter))modelFilter="all";
  }

  /** 健康结算只更新健康和首选 Key，避免重读账户、模型、权限和验证报告。 */
  async function readHealth():Promise<void>{
    const snapshot=await VelaService.providers();
    if(stopped)return;
    nextCooldownEnd=Date.parse(snapshot.nextCooldownEnd);
    const byID=new Map(snapshot.providers.map(row=>[row.provider.id,row]));
    for(const row of rows){
      const latest=byID.get(row.provider.id);
      if(!latest)continue;
      if(row.health.state!==latest.health.state||row.health.percent!==latest.health.percent||row.health.reason!==latest.health.reason)row.health=latest.health;
      if(row.preferredKey?.id!==latest.preferredKey?.id)row.preferredKey=latest.preferredKey;
    }
  }

  /** 验证任务结束时单独更新报告，其他本地快照不受报告读取失败影响。 */
  async function readVerification():Promise<void>{
    const snapshot=await VelaService.verification();
    if(!stopped)verification=snapshot;
  }

  /** 每轮只等待本批数据，持续到达的健康事件不能阻塞保存或删除操作完成。 */
  async function readBatch():Promise<void>{
    reading=scheduled;
    scheduled=null;
    try{
      if(stopped)return;
      const dashboard=pendingDashboard, health=pendingHealth, reports=pendingVerification;
      pendingDashboard=pendingHealth=pendingVerification=false;
      if(dashboard&&reports)error="";
      const tasks=[];
      if(dashboard)tasks.push(readDashboard());
      else if(health)tasks.push(readHealth());
      if(reports)tasks.push(readVerification());
      const results=await Promise.allSettled(tasks);
      for(const result of results)if(!stopped&&result.status==="rejected")error=message(result.reason);
    }finally{reading=null;loading=false;}
  }

  /** 变更事件只重读相关数据，窗口恢复和配置写入使用完整快照。 */
  function reload(scope:RefreshScope):Promise<void>{
    if(stopped||!isMyGo()){loading=false;return Promise.resolve();}
    if(scope==="all"||scope==="accounts")pendingDashboard=true;
    if(scope==="health")pendingHealth=true;
    if(scope==="all"||scope==="verification")pendingVerification=true;
    return scheduled??=(reading??Promise.resolve()).then(readBatch);
  }

  /** 手动重读只查询本地，不访问上游。 */
  function load():Promise<void>{return reload("all");}

  $effect(()=>{
    if(nextCooldownEnd<=0||!Number.isFinite(nextCooldownEnd))return;
    const timer=setTimeout(()=>{void reload("health");},Math.max(0,nextCooldownEnd-Date.now()));
    return()=>clearTimeout(timer);
  });
  onMount(()=>{
    /** 隐藏期间略过后台通知，恢复可见时重新获取当前完整快照。 */
    const visible=(scope:RefreshScope)=>{if(document.visibilityState==="visible")void reload(scope);};
    /** 页面恢复后不沿用隐藏期间的健康状态。 */
    const restored=()=>visible("all");
    document.addEventListener("visibilitychange",restored);
    const unsubscribeVisible=isMyGo()?events.windowVisible.on(restored):()=>{};
    const unsubscribeAccounts=isMyGo()?events.providerAccountsRefreshed.on((notice)=>{visible("accounts");if(notice?.manual&&!refreshing&&notice.report?.failures?.length)refreshFailures=notice.report.failures;}):()=>{};
    const unsubscribeHealth=isMyGo()?events.providerKeyHealthChanged.on(()=>visible("health")):()=>{};
    const unsubscribeVerification=isMyGo()?events.verificationProgress.on((progress)=>{
      if(!progress.running)visible("verification");
    }):()=>{};
    void load();
    return()=>{unsubscribeVerification();unsubscribeHealth();unsubscribeVisible();unsubscribeAccounts();stopped=true;document.removeEventListener("visibilitychange",restored);};
  });
  /** 主动刷新结束后先重读已落库结果；失败项另行展示可识别对象及原因。 */
  async function refresh():Promise<void>{
    refreshing=true;
    error="";
    try{
      await reload("accounts");
      if(stopped)return;
      const result=await VelaService.refreshProviderAccounts("");
      await reload("accounts");
      if(stopped)return;
      refreshFailures=result.failures;
      if(!refreshFailures.length)notify("账户与上游信息刷新已完成");
    }catch(cause){error=message(cause);}
    finally{refreshing=false;}
  }
  /** 失败对象按本地身份定位；已停用或快照缺失的 Key 用 ID 辨认。 */
  function syncFailureTarget(failure:ProviderSyncFailure):string{
    const provider=rows.find((row)=>row.provider.id===failure.providerId)?.provider.name??failure.providerId;
    if(!failure.keyId)return provider;
    return `${provider} · Key ${keyNames.get(failure.keyId)??failure.keyId}`;
  }
  /** 创建后打开新供应商详情，编辑后留在列表。 */
  async function saveProvider(draft:ProviderDraft):Promise<void>{busy=true;formError="";try{const created=!editing;const provider=editing?await VelaService.updateProvider(editing.id,draft):await VelaService.createProvider(draft);editorOpen=false;await load();if(created)detailID=provider.id;notify(created?"供应商已创建，请继续添加 Key":"供应商已更新");}catch(cause){formError=message(cause);}finally{busy=false;}}
  /** 启停独立于整行详情事件，保存失败后显示原状态。 */
  async function setEnabled(provider:Provider,value:boolean):Promise<void>{busy=true;try{await VelaService.setProviderEnabled(provider.id,value);await load();notify(value?"供应商已启用":"供应商已停用");}catch(cause){notify(message(cause));}finally{busy=false;}}
  /** 删除只在二次确认后调用，真实关联清理由数据库事务与外键完成。 */
  async function remove():Promise<void>{if(!deleting)return;busy=true;formError="";try{await VelaService.deleteProvider(deleting.id);if(detailID===deleting.id)detailID="";deleting=null;await load();notify("供应商及其关联配置已删除");}catch(cause){formError=message(cause);}finally{busy=false;}}
  /** 按计划有效组合统计可用结论，重复复测不累加覆盖。 */
  function verificationSummary(id:string):string{
    const plan=verification?.plans.find((item)=>item.providerId===id);
    if(!plan)return "尚未检测";
    const lines=plan.lines.filter((line)=>verification?.targets.some((target)=>target.providerId===id&&target.modelId===line.modelId&&target.keyId===line.keyId&&!target.reason));
    const reports=lines.flatMap((line)=>verification?.reports.filter((report)=>report.target.providerId===id&&report.target.modelId===line.modelId&&report.target.keyId===line.keyId&&report.target.protocol===line.protocol&&report.target.effort===line.effort&&report.state==="complete"&&report.conclusion!=="insufficient")??[]);
    if(!reports.length)return "尚未检测";
    const differences=reports.filter((report)=>report.conclusion==="difference").length;
    return `已测 ${reports.length}/${lines.length} · ${differences} 项差异`;
  }
  /** 最新检测时间来自当前供应商真实报告，不使用原型常量。 */
  function verificationTime(id:string):string{
    const times=verification?.reports.filter((report)=>report.target.providerId===id).map((report)=>report.time)??[];
    return times.length?new Date(Math.max(...times)).toLocaleString():"";
  }
  /** 常见币种使用符号展示；未知币种保留代码，避免丢失原币种语义。 */
  const currencyDisplay:Record<string,{symbol:string;name:string}>={USD:{symbol:"$",name:"美元"},CNY:{symbol:"¥",name:"人民币"},JPY:{symbol:"¥",name:"日元"},EUR:{symbol:"€",name:"欧元"},GBP:{symbol:"£",name:"英镑"}};
  /** 零余额原样展示，未查询成功与查询失败不能冒充零。 */
  function balance(account:DashboardAccount|undefined):BalanceDisplay{
    const value=account?.amount;
    if(value===null||value===undefined)return {symbol:"",amount:"—",label:"余额未知",available:false};
    const currency=account?.currency?.toUpperCase()||"";
    const meta=currencyDisplay[currency];
    const amount=value.toFixed(2);
    return {symbol:meta?.symbol??(currency||"¤"),amount,label:`${meta?.name??(currency||"未知币种")} ${amount}${currency?`（${currency}）`:""}`,available:true};
  }
  /** 倍率未知与有效零倍率必须分开展示，避免把未知结果伪装成 1×。 */
  function multiplier(value:number|null|undefined):string{return value===null||value===undefined?"倍率未知":`${value}×`;}
  /** 完整点击才打开详情，避免遮罩在按下时关闭后，松开事件穿透到行；行内控件各自处理。 */
  function openRow(event:MouseEvent,id:string):void{if(event.target instanceof Element&&event.target.closest("button,a,input,[role=switch]"))return;detailID=id;}
</script>
<section class="provider-page list-page">
  <PageHeader title="供应商" description="管理上游站点、密钥、模型关联与账户信息。" />
  <section class="provider-surface list-surface">
  {#if !isMyGo()}<Alert.Root variant="info"><Alert.Description>浏览器预览：供应商业务需在桌面应用中使用；此处不生成演示数据或模拟保存。</Alert.Description></Alert.Root>{/if}
  {#if error}<Alert.Root variant="inline-error"><Alert.Description>{error}<Button variant="ghost" size="sm" onclick={load}>重新读取</Button></Alert.Description></Alert.Root>{/if}
    <div class="provider-toolbar"><InputGroup.Root class="provider-search"><InputGroup.Input aria-label="搜索供应商" bind:value={query} placeholder="搜索名称、主站或关联模型"/><InputGroup.Addon><Search/></InputGroup.Addon></InputGroup.Root><div class="provider-filter"><Choice bind:value={modelFilter} label="按关联模型筛选" options={modelOptions}/></div><ToggleGroup.Root type="single" value={status} onValueChange={(value)=>{if(value)status=value;}} variant="segmented" size="xs" spacing={1} aria-label="供应商状态筛选">{#each [{value:"all",label:"全部",count:rows.length},{value:"enabled",label:"已启用",count:rows.filter((row)=>row.provider.enabled).length},{value:"disabled",label:"已停用",count:rows.filter((row)=>!row.provider.enabled).length}] as item}<ToggleGroup.Item value={item.value}>{item.label} <span>{item.count}</span></ToggleGroup.Item>{/each}</ToggleGroup.Root><div class="provider-toolbar-actions"><Button onclick={refresh} variant="ghost" size="icon-sm" aria-label={refreshing?"正在刷新上游信息":"刷新上游信息"}  aria-busy={refreshing} disabled={!isMyGo()||refreshing||loading||!rows.length} ><RefreshCw class={refreshing ? "animate-spin" : ""}/></Button><Button disabled={!isMyGo()||!defaults} onclick={()=>{editing=null;formError="";editorOpen=true;}}><Plus data-icon="inline-start"/>添加供应商</Button></div></div>
    <!-- 独立滚动区需要键盘焦点，支持方向键与翻页键浏览列表。 -->
    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div class="list-scroll" role="region" aria-label="供应商列表内容" tabindex="0" use:tableLayout={{columns: providerColumns, identity: columnIdentity, ready: !loading}}>
    <Table.Root role="table" class="provider-table provider-list-table">
      <!-- 列边界由共享预算分配；名称集合变化允许重测，筛选及状态变化沿用同周期宽度。 -->
      <colgroup>
        <col class="provider-col-name" /><col class="provider-col-balance" />
        <col class="provider-col-key" /><col class="provider-col-multiplier" />
        <col class="provider-col-health" /><col class="provider-col-verification" />
        <col class="provider-col-status" /><col class="provider-col-actions" />
      </colgroup><Table.Header role="rowgroup" variant="list"><Table.Row role="row"><Table.Head role="columnheader">供应商</Table.Head><Table.Head role="columnheader" data-align="number">余额</Table.Head><Table.Head role="columnheader">首选 Key</Table.Head><Table.Head role="columnheader" data-align="control">倍率</Table.Head><Table.Head role="columnheader">健康</Table.Head><Table.Head role="columnheader">模型验证</Table.Head><Table.Head role="columnheader" data-align="control">状态</Table.Head><Table.Head role="columnheader" data-align="control">操作</Table.Head></Table.Row></Table.Header><Table.Body role="rowgroup">{#each filtered as row(row.provider.id)}{@const provider=row.provider}{@const account=accounts[provider.id]}{@const display=balance(account)}
      <!-- 名称按钮提供键盘入口，整行点击仅扩展鼠标命中区域。 -->
      <!-- svelte-ignore a11y_click_events_have_key_events a11y_no_noninteractive_element_interactions -->
      <Table.Row role="row" data-disabled={!provider.enabled} onclick={(event)=>openRow(event,provider.id)}>
        <Table.Cell role="cell" class="provider-main" data-label="供应商">{@render providerIdentity(provider)}{#if rowErrors[provider.id]}<small class="text-destructive">{rowErrors[provider.id]}</small>{/if}</Table.Cell>
        <Table.Cell role="cell" data-label="余额" data-align="number"><QueryStatusHint label={display.label} mode={rowErrors[provider.id]?"unavailable":account?.mode?"query":"unconfigured"} status={account?.status} available={display.available}><span class="provider-balance" class:is-empty={!display.available}>{#if display.symbol}<span class="provider-currency-symbol" aria-hidden="true">{display.symbol}</span>{/if}<span>{display.amount}</span></span></QueryStatusHint></Table.Cell>
        <Table.Cell role="cell" data-label="首选 Key">{@render preferredKey(row)}</Table.Cell>
        <Table.Cell role="cell" data-label="倍率" data-align="control">{#if row.preferredKey}{@const queryState=keyQueries[row.preferredKey.id]}<QueryStatusHint label={`倍率 ${multiplier(row.preferredKey.multiplier)}`} mode={!queryState||queryState.multiplierSource==="manual"?"manual":"query"} status={queryState?.multiplierStatus} available={row.preferredKey.multiplier!==null}><Badge variant={row.preferredKey.multiplier===null?"neutral":"info"}>{multiplier(row.preferredKey.multiplier)}</Badge></QueryStatusHint>{/if}</Table.Cell>
        <Table.Cell role="cell" data-label="健康"><Badge variant={row.health.state === "normal" ? "positive" : row.health.state === "abnormal" || row.health.state === "circuit" ? "negative" : row.health.state === "degraded" ? "warning" : "neutral"}>{#if row.health.state === "circuit"}<ShieldAlert aria-hidden="true" />{/if}{({normal:"正常",degraded:"降级",abnormal:"异常",circuit:"熔断",unavailable:"不可用"})[row.health.state]}</Badge></Table.Cell>
        <Table.Cell role="cell" data-label="模型验证"><Hint overflowOnly text={verificationSummary(provider.id)}>{#snippet children(hintProps8)}<span {...hintProps8} class="block truncate text-[11px] text-muted-foreground">{verificationSummary(provider.id)}</span>{/snippet}</Hint>{#if verificationTime(provider.id)}<Hint overflowOnly text={verificationTime(provider.id)}>{#snippet children(hintProps7)}<small {...hintProps7} class="block truncate text-[10px] text-muted-foreground" >{verificationTime(provider.id)}</small>{/snippet}</Hint>{/if}</Table.Cell>
        <Table.Cell role="cell" data-label="状态" data-align="control"><Switch checked={provider.enabled} disabled={busy} aria-label={`${provider.enabled?"停用":"启用"}供应商 ${provider.name}`} onCheckedChange={(value)=>setEnabled(provider,value)}/></Table.Cell>
        <Table.Cell role="cell" data-label="操作" data-align="control"><div class="provider-actions provider-row-actions"><Button onclick={()=>detailID=provider.id} variant="ghost" size="row-action" aria-label={`管理 ${provider.name}`}  ><SlidersHorizontal/></Button><Button onclick={()=>{editing=provider;formError="";editorOpen=true;}} variant="ghost" size="row-action" aria-label={`编辑 ${provider.name}`}  ><Pencil/></Button><Button onclick={()=>accountProvider=provider} variant="ghost" size="row-action" aria-label={`${provider.name} 账户与同步`}  ><Wallet/></Button><Button onclick={()=>{deleting=provider;formError="";}} variant="ghost-destructive" size="row-action" aria-label={`删除 ${provider.name}`}><Trash2/></Button></div></Table.Cell>
      </Table.Row>
    {/each}</Table.Body></Table.Root>
    <div inert aria-hidden="true" style="position:absolute;visibility:hidden;pointer-events:none;width:0;height:0;overflow:hidden">
      <!-- 全集样本不可见且不可聚焦，复用同一shadcn表格及内容片段。 -->
      <Table.Root class="provider-table provider-list-table">
        <Table.Body>
          {#each rows as row(row.provider.id)}
            <Table.Row><Table.Cell>{@render providerIdentity(row.provider)}</Table.Cell><Table.Cell></Table.Cell><Table.Cell>{@render preferredKey(row)}</Table.Cell></Table.Row>
          {/each}
        </Table.Body>
      </Table.Root>
    </div>

    {#if loading}<Empty.Root>正在读取供应商…</Empty.Root>{:else if !filtered.length}<Empty.Root>{rows.length?"没有符合条件的供应商":"尚未添加供应商"}{#if rows.length}<Button variant="outline" onclick={()=>{query="";status="all";modelFilter="all";}}>清空筛选</Button>{:else}<Button variant="outline" disabled={!isMyGo()||!defaults} onclick={()=>{editing=null;formError="";editorOpen=true;}}>添加供应商</Button>{/if}</Empty.Root>{/if}
    </div>
  </section>
</section>
<!-- 仅主动刷新展示本批失败明细；后台定时采集保持静默。 -->
<Dialog.Root open={refreshFailures.length>0} onOpenChange={(open)=>{if(!open)refreshFailures=[];}}>
  <Dialog.Content>
    <Dialog.Header>
      <Dialog.Title>上游同步有 {refreshFailures.length} 项失败</Dialog.Title>
      <Dialog.Description>失败项保留上次有效值。</Dialog.Description>
    </Dialog.Header>
    <ul class="min-w-0 divide-y [overflow-wrap:anywhere]">
      {#each refreshFailures as failure}
        <li class="py-2 first:pt-0 last:pb-0">
          <p class="font-medium">{syncFailureTarget(failure)} · {failure.label}</p>
          <p class="text-muted-foreground">{failure.error}</p>
        </li>
      {/each}
    </ul>
    <Dialog.Footer><Button onclick={()=>refreshFailures=[]}>知道了</Button></Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
<Dialog.Root open={editorOpen} onOpenChange={(value)=>{if(!busy)editorOpen=value;}}><Dialog.Content class="provider-form-dialog provider-editor-dialog" showCloseButton={!busy} onInteractOutside={(event)=>{if(busy)event.preventDefault();}} onEscapeKeydown={(event)=>{if(busy)event.preventDefault();}}><Dialog.Header><Dialog.Title>{editing?"编辑供应商":"添加供应商"}</Dialog.Title><Dialog.Description>密钥和模型在创建后的供应商详情中维护。</Dialog.Description></Dialog.Header>{#if editorOpen&&defaults}<ProviderForm provider={editing} {defaults} {busy} error={formError} onsave={saveProvider} onclose={()=>editorOpen=false}/>{/if}</Dialog.Content></Dialog.Root>
<Sheet.Root open={selected!==null} onOpenChange={(value)=>{if(!value)detailID="";}}><Sheet.Content variant="wide" class="provider-drawer">{#if selected&&defaults}{#key selected.id}<ProviderDetails provider={selected} {defaults} providerQueryMode={accounts[selected.id]?.mode??""} onupdated={load} {notify}/>{/key}{/if}</Sheet.Content></Sheet.Root>
<Dialog.Root open={accountProvider!==null} onOpenChange={(value)=>{if(!value&&!accountBusy)accountProvider=null;}}><Dialog.Content class="provider-form-dialog provider-account-dialog" showCloseButton={!accountBusy} onInteractOutside={(event)=>{if(accountBusy)event.preventDefault();}} onEscapeKeydown={(event)=>{if(accountBusy)event.preventDefault();}}><Dialog.Header><Dialog.Title>账户与同步</Dialog.Title><Dialog.Description>{accountProvider?.name} · 默认查询连接与余额；Key 来源跟随此连接，也可在 Key 内配置独立 Sub2API 覆盖。</Dialog.Description></Dialog.Header>{#if accountProvider}<AccountForm providerID={accountProvider.id} baseURL={accountProvider.url} onbusy={(value)=>accountBusy=value} {notify} onclose={()=>accountProvider=null} onupdated={load}/>{/if}</Dialog.Content></Dialog.Root>
<Dialog.Root open={deleting!==null} onOpenChange={(value)=>{if(!busy&&!value)deleting=null;}}><Dialog.Content><Dialog.Header><Dialog.Title>删除供应商？</Dialog.Title><Dialog.Description>确认删除“{deleting?.name}”？它的全部 Key、凭据、模型关联、模型权限、映射和账户配置将一并删除，统一模型保持不变。</Dialog.Description></Dialog.Header>{#if formError}<Alert.Root variant="inline-error"><Alert.Description>{formError}</Alert.Description></Alert.Root>{/if}<Dialog.Footer><Button variant="outline" disabled={busy} onclick={()=>deleting=null}>取消</Button><Button variant="destructive" disabled={busy} onclick={remove}>确认删除</Button></Dialog.Footer></Dialog.Content></Dialog.Root>

<!-- 可见行与全集测量样本复用同一信息结构，避免图标和文字预算分叉。 -->
{#snippet providerIdentity(provider: Provider)}
  <div class="provider-identity" data-column-line>
    <span class="provider-avatar">{provider.name.slice(0,1).toUpperCase()}</span>
    <Hint overflowOnly text={provider.name}>
      {#snippet children(hintProps1)}
        <Button variant="text" size="table-inline" {...mergeProps(hintProps1, { onclick: ()=>detailID=provider.id })} class="provider-name" data-column-text>{provider.name}</Button>
      {/snippet}
    </Hint>
    {#if provider.website}
      <Hint overflowOnly={false} text={`打开 ${provider.name} 主站`}>
        {#snippet children(hintPropsWeb)}
          <a {...hintPropsWeb} href={provider.website} target="_blank" rel="noreferrer" aria-label={`打开 ${provider.name} 主站`} onclick={(event) => event.stopPropagation()}><ExternalLink class="size-3 text-muted-foreground"/></a>
        {/snippet}
      </Hint>
    {/if}
  </div>
{/snippet}
<!-- 首选Key与其测量样本共用真实文字样式，不预留不存在的装饰。 -->
{#snippet preferredKey(row: ProviderOverview)}
  {#if row.preferredKey}
    <div class="provider-key-summary" data-column-line aria-label={`首选 Key ${row.preferredKey.name}`}>
      <Hint overflowOnly text={row.preferredKey.name}>
        {#snippet children(hintProps5)}
          {#if row.preferredKey}<span {...hintProps5} class="provider-key-name" data-column-text>{row.preferredKey.name}</span>{/if}
        {/snippet}
      </Hint>
    </div>
  {/if}
{/snippet}
