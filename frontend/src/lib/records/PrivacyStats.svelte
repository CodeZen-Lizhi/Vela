<script lang="ts">
  import { VelaService } from "$lib/generated/mygo";
  import { Button } from "$lib/components/ui/button";
  import { Progress } from "$lib/components/ui/progress";
  import * as Table from "$lib/components/ui/table";
  import * as Card from "$lib/components/ui/card";
  import { RefreshCw, ChevronLeft, ChevronRight } from "@lucide/svelte";
  import { getLocalTimeZone, today, parseDate } from "@internationalized/date";
  import OverviewDateRange, { type OverviewRange } from "$lib/overview/OverviewDateRange.svelte";
  import { privacyLabel, privacyHits } from "$lib/settings/privacy";
  import { errorMessage } from "$lib/settings/sections";
  import { date, recordTarget } from "./display";

  import { isMyGo } from "mygo-runtime";
  import PageHeader from "$lib/components/PageHeader.svelte";
  import type { Notify } from "$lib/settings/sections";
  import Detail from "./Detail.svelte";

  /** 请求详情抽屉的操作反馈。 */
  let { notify }: { notify: Notify } = $props();
  /** 仅桌面端可查询本地统计。 */
  const desktop = isMyGo();
  /** 当前选中的请求 ID，空串表示关闭抽屉。 */
  let selected = $state("");
  /** 日期范围按本机自然日换算，结束日取次日零点之前。 */
  const timezone=getLocalTimeZone();
  const first="1970-01-01";
  const initialDay=today(timezone).toString();
  let latest=$state(initialDay);
  let start=$state(initialDay), end=$state(initialDay), range=$state<OverviewRange>("today");
  let page=$state(1), revision=$state(0), error=$state("");
  let stats=$state<Awaited<ReturnType<typeof VelaService.privacyStats>>>();

  /** 刷新时重新计算跨日的快捷范围，自定义区间保持不变。 */
  function setRange(next:OverviewRange,from?:string,to?:string) {
    const now=today(timezone);
    latest=now.toString();
    range=next;
    start=from??(next==="all"?first:now.subtract({days:next==="month"?29:next==="week"?6:0}).toString());
    end=to??latest;
    page=1;
    revision++;
  }

  $effect(()=>{
    if(!desktop) return;
    revision;
    const from=parseDate(start).toDate(timezone).getTime();
    const to=parseDate(end).add({days:1}).toDate(timezone).getTime();
    let stale=false;
    stats=undefined;
    error="";
    VelaService.privacyStats(from,to,page).then(data=>{
      if(stale) return;
      const pages=Math.max(1,Math.ceil(data.total/20));
      if(page>pages) page=pages;
      else stats=data;
    }).catch(reason=>{ if(!stale) error=errorMessage(reason); });
    return ()=>{stale=true};
  });
</script>

<div class="workspace-page">
  <PageHeader title="脱敏统计" description="查看保留的请求记录中敏感信息的命中、拦截和处理耗时。" />
  <div class="workspace-content">
    <div class="flex gap-3 items-center flex-wrap">
      <OverviewDateRange {range} {start} {end} {timezone} min={first} max={latest} disabled={!desktop}
        onPresetChange={next=>setRange(next)} onDateChange={(a,b)=>setRange("custom",a,b)}/>
      {#if range==="custom"}<span class="text-xs">{start} 至 {end}</span>{/if}
      <Button class="ml-auto" variant="outline" size="sm" disabled={!desktop}
        onclick={()=>range==="custom"?setRange(range,start,end):setRange(range)}><RefreshCw/>刷新</Button>
    </div>
    {#if !desktop}
      <p>请在 Vela 桌面应用中查询脱敏统计。</p>
    {:else if error}
      <p role="alert" class="text-destructive">{error}</p>
    {:else if !stats}
      <p role="status">正在读取脱敏统计…</p>
    {:else}
      {@const pages=Math.ceil(stats.total/20)}
      <div class="grid grid-cols-4 gap-3">
        {#each [["脱敏请求",stats.requests],["命中次数",stats.hits],["拦截请求",stats.blocked],["平均处理耗时",stats.total?(stats.micros/stats.total/1000).toFixed(2)+" ms":"—"]] as [label,value]}
          <Card.Root size="sm"><Card.Content>
            <div class="text-xs text-muted-foreground">{label}</div>
            <strong class="text-lg tabular-nums">{value}</strong>
          </Card.Content></Card.Root>
        {/each}
      </div>
      {#if !stats.total}
        <p class="text-center py-12 text-muted-foreground">保留的请求记录中，该范围暂无命中。</p>
      {:else}
        <div class="grid grid-cols-3 gap-3">
          {@render distribution("每日命中请求",Object.entries(stats.days).sort().reverse())}
          {@render distribution("敏感类型 · 次",Object.entries(stats.kinds).sort((a,b)=>b[1]-a[1]),true)}
          {@render distribution("供应商 · 请求",Object.entries(stats.providers).sort((a,b)=>b[1]-a[1]))}
        </div>
        <section class="settings-card">
          <div class="setting-row">
            <strong>命中明细 · {stats.total} 条</strong>
            <nav class="records-pagination-nav" aria-label="脱敏明细分页">
              <Button variant="ghost" size="icon-sm" aria-label="上一页" disabled={page<=1} onclick={()=>page--}><ChevronLeft/></Button>
              {page} / {pages}
              <Button variant="ghost" size="icon-sm" aria-label="下一页" disabled={page>=pages} onclick={()=>page++}><ChevronRight/></Button>
            </nav>
          </div>
          <Table.Root>
            <Table.Header><Table.Row>
              {#each ["时间","模型 / 供应商","命中类型","命中处数","耗时"] as title}<Table.Head>{title}</Table.Head>{/each}
            </Table.Row></Table.Header>
            <Table.Body>
              {#each stats.rows as row (row.id)}
                {#if row.privacy}
                  <Table.Row class="record-row" role="button" tabindex={0} data-record-id={row.id} aria-haspopup="dialog"
                    onclick={()=>selected = row.id} onkeydown={e=>{if(e.key==="Enter"||e.key===" "){e.preventDefault(); selected = row.id}}}>
                    <Table.Cell>{date(row.startedAt)}<br/>{date(row.startedAt,"day")}</Table.Cell>
                    <Table.Cell class="max-w-48 whitespace-normal wrap-anywhere">{row.model}<br/>{recordTarget(row).providerName}</Table.Cell>
                    <Table.Cell class="whitespace-normal wrap-anywhere">{privacyHits(row.privacy.kinds)}</Table.Cell>
                    <Table.Cell>{row.privacy.hits}{row.privacy.blocked?" · 已拦截":""}</Table.Cell>
                    <Table.Cell>{(row.privacy.micros/1000).toFixed(2)} ms</Table.Cell>
                  </Table.Row>
                {/if}
              {/each}
            </Table.Body>
          </Table.Root>
        </section>
      {/if}
    {/if}

    <!-- 以同组峰值为刻度，保留每项实际数量。 -->
    {#snippet distribution(title:string,values:[string,number][],types=false)}
      {@const max=values.reduce((m,[,n])=>Math.max(m,n),1)}
      <Card.Root size="sm">
        <Card.Header><Card.Title>{title}</Card.Title></Card.Header>
        <Card.Content class="grid gap-3 max-h-48 overflow-auto text-xs">
          {#each values as [key,n]}
            {@const label=types?privacyLabel(key):key}
            <div class="min-w-0">
              <div class="flex gap-2 justify-between mb-1"><span class="truncate" title={label}>{label}</span>{n}</div>
              <Progress value={n} {max} aria-label={label}/>
            </div>
          {:else}—{/each}
        </Card.Content>
      </Card.Root>
    {/snippet}
  </div>
</div>
<Detail id={selected} onclose={() => (selected = "")} {notify} />
