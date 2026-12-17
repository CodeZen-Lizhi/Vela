<script lang="ts">
  import PageHeader from "$lib/components/PageHeader.svelte";
  import { Button } from "$lib/components/ui/button";
  import * as Alert from "$lib/components/ui/alert";
  import * as Empty from "$lib/components/ui/empty";
  import * as Table from "$lib/components/ui/table";
  import { Hint } from "$lib/components/ui/tooltip";
  import OverviewDateRange, {
    type OverviewRange,
  } from "$lib/overview/OverviewDateRange.svelte";
  import {
    VelaService,
    type PrivacyPage,
    type RecordsRecord,
  } from "$lib/generated/mygo";
  import { errorMessage } from "$lib/settings/sections";
  import { privacyLabel } from "$lib/settings/privacy";
  import {
    ChevronDown,
    ChevronLeft,
    ChevronRight,
    LoaderCircle,
    RefreshCw,
    ShieldCheck,
  } from "@lucide/svelte";
  import {
    getLocalTimeZone,
    parseDate,
    today,
  } from "@internationalized/date";
  import { isMyGo } from "mygo-runtime";
  import { date, number, recordTarget } from "./display";
  import PrivacyRecordDetail from "./PrivacyRecordDetail.svelte";
  import "./privacy.css";

  /** 独立脱敏记录页读取本机分页统计，不携带原始敏感值。 */
  const desktop = isMyGo();
  const timezone = getLocalTimeZone();
  const firstDay = "1970-01-01";
  const pageSize = 20;
  const initialDay = today(timezone).toString();

  let latest = $state(initialDay);
  let start = $state(initialDay);
  let end = $state(initialDay);
  let range = $state<OverviewRange>("today");
  let page = $state(1);
  let revision = $state(0);
  let loading = $state(desktop);
  let error = $state("");
  let stats = $state<PrivacyPage | null>(null);
  let openID = $state("");

  const pages = $derived(
    Math.max(1, Math.ceil((stats?.total ?? 0) / pageSize)),
  );

  /** 切换快捷范围时重算跨日边界，回到第一页并关闭已显示的原值。 */
  function setRange(
    next: OverviewRange,
    from?: string,
    to?: string,
  ): void {
    const now = today(timezone);
    latest = now.toString();
    range = next;
    start =
      from ??
      (next === "all"
        ? firstDay
        : now
            .subtract({
              days: next === "month" ? 29 : next === "week" ? 6 : 0,
            })
            .toString());
    end = to ?? now.toString();
    page = 1;
    openID = "";
    revision++;
  }

  /** 刷新重算快捷范围的当前日期；自定义区间保持原起止日。 */
  function refresh(): void {
    if (range === "custom") {
      openID = "";
      revision++;
      return;
    }
    setRange(range);
  }

  /** 翻页或收起记录都会销毁已显示的原值状态。 */
  function turn(next: number): void {
    openID = "";
    page = next;
  }

  /** 展开或收起一行；收起后子组件卸载并清除已查看原值。 */
  function toggle(id: string): void {
    openID = openID === id ? "" : id;
  }

  /** 整行可点击，文本选择与行内按钮仍独立处理。 */
  function toggleFromRow(event: MouseEvent, id: string): void {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      window.getSelection()?.toString().trim()
    )
      return;
    if (
      event.target instanceof Element &&
      event.target.closest("button,a,input,select,textarea")
    )
      return;
    toggle(id);
  }

  /** 每次查询或页码变化都读取新快照，旧响应不能覆盖当前范围。 */
  $effect(() => {
    if (!desktop) return;
    revision;
    const requestedPage = page;
    const requestedStart = start;
    const requestedEnd = end;
    const from = parseDate(requestedStart).toDate(timezone).getTime();
    const to = parseDate(requestedEnd).add({ days: 1 }).toDate(timezone).getTime();
    let stale = false;
    openID = "";
    stats = null;
    loading = true;
    error = "";
    void VelaService.privacyStats(from, to, requestedPage)
      .then((data) => {
        if (stale) return;
        const nextPages = Math.max(1, Math.ceil(data.total / pageSize));
        if (requestedPage > nextPages) {
          page = nextPages;
          return;
        }
        stats = data;
        loading = false;
      })
      .catch((cause) => {
        if (stale) return;
        error = errorMessage(cause);
        loading = false;
      });
    return () => {
      stale = true;
    };
  });

  /** 摘要用的人性化范围说明，自定义区间保留实际起止日。 */
  function rangeScope(
    value: OverviewRange,
    rangeStart: string,
    rangeEnd: string,
  ): string {
    if (value === "today") return "今天";
    if (value === "week") return "近 7 天";
    if (value === "month") return "近 30 天";
    if (value === "all") return "全部记录中";
    if (rangeStart === rangeEnd) return shortDay(rangeStart);
    return `${shortDay(rangeStart)} 至 ${shortDay(rangeEnd)}`;
  }

  /** 自定义日期只展示月日；跨年时保留年份避免歧义。 */
  function shortDay(value: string): string {
    const [year, month, day] = value.split("-");
    const text = `${Number(month)}月${Number(day)}日`;
    return year === latest.slice(0, 4) ? text : `${year}年${text}`;
  }

  /** 列表次行显示今天、昨天或本机日历日期。 */
  function dayLabel(timestamp: number): string {
    const value = new Date(timestamp);
    const now = new Date();
    const dayStart = (dateValue: Date): number =>
      new Date(
        dateValue.getFullYear(),
        dateValue.getMonth(),
        dateValue.getDate(),
      ).getTime();
    const days = Math.round((dayStart(now) - dayStart(value)) / 86_400_000);
    if (days === 0) return "今天";
    if (days === 1) return "昨天";
    const monthDay = `${value.getMonth() + 1}月${value.getDate()}日`;
    return value.getFullYear() === now.getFullYear()
      ? monthDay
      : `${value.getFullYear()}年${monthDay}`;
  }

  /** 优先展示历史显示名，其次退回统一调用名与模型 ID。 */
  function modelName(row: RecordsRecord): string {
    return row.modelName || row.model || row.modelId || "未知模型";
  }

  /** 次行优先显示统一调用名，旧记录缺失时退回稳定身份。 */
  function modelID(row: RecordsRecord): string {
    return row.model || row.modelId || "—";
  }
</script>

<div class="workspace-page privacy-page">
  <PageHeader
    title="脱敏记录"
    description="查看 Vela 在发送内容前识别并替换了哪些敏感信息。原始内容不会出现在这里。"
  >
    {#snippet actions()}
      <OverviewDateRange
        {range}
        {start}
        {end}
        min={firstDay}
        max={latest}
        {timezone}
        disabled={!desktop || loading}
        onPresetChange={(next) => setRange(next)}
        onDateChange={(from, to) => setRange("custom", from, to)}
      />
      <Button
        variant="outline"
        size="sm"
        disabled={!desktop || loading}
        onclick={refresh}
      >
        <RefreshCw class={loading ? "privacy-spin" : undefined} aria-hidden="true" />刷新
      </Button>
    {/snippet}
  </PageHeader>

  <div class="privacy-stage">
    {#if !desktop}
      <Alert.Root variant="info">
        <Alert.Description>
          请在 Vela 桌面应用中查看脱敏记录。
        </Alert.Description>
      </Alert.Root>
    {:else if error}
      <Alert.Root variant="destructive">
        <Alert.Description>
          {error}
          <Button variant="outline" size="sm" onclick={refresh}>重试</Button>
        </Alert.Description>
      </Alert.Root>
    {:else if loading && !stats}
      <Empty.Root class="privacy-empty-surface" role="status">
        <Empty.Media>
          <LoaderCircle class="size-4 privacy-spin" aria-hidden="true" />
        </Empty.Media>
        <Empty.Title>正在读取脱敏记录…</Empty.Title>
        <Empty.Description>正在核对所选时间范围内的脱敏结果。</Empty.Description>
      </Empty.Root>
    {:else if stats}
      <section
        class="privacy-surface list-surface"
        aria-label="脱敏记录列表"
        aria-busy={loading}
      >
        <div class="privacy-summary-band" aria-live="polite">
          <span class="privacy-summary-icon" aria-hidden="true">
            <ShieldCheck />
          </span>
          <p class="privacy-summary-copy">
            <span>
              {rangeScope(range, start, end)}有
              <strong>{number(stats.requests)}</strong> 条记录完成脱敏，共替换
              <strong>{number(stats.hits)}</strong> 处敏感信息。
            </span>
            {#if stats.blocked > 0}
              <span class="privacy-summary-extra">
                另有 <strong>{number(stats.blocked)}</strong> 条记录在发送前被拦截。
              </span>
            {/if}
          </p>
        </div>

        {#if stats.rows.length}
          <!-- 独立滚动区需要键盘焦点，支持方向键与翻页键浏览列表。 -->
          <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
          <div
            class="privacy-table-scroll list-scroll"
            role="region"
            aria-label="脱敏记录列表内容"
            tabindex="0"
          >
            <Table.Root class="privacy-table">
              <colgroup>
                <col class="privacy-col-time" />
                <col class="privacy-col-result" />
                <col class="privacy-col-model" />
                <col class="privacy-col-provider" />
                <col class="privacy-col-kinds" />
                <col class="privacy-col-hits" />
                <col class="privacy-col-toggle" />
              </colgroup>
              <Table.Header variant="list">
                <Table.Row>
                  <Table.Head>时间</Table.Head>
                  <Table.Head>处理结果</Table.Head>
                  <Table.Head>处理模型</Table.Head>
                  <Table.Head>供应商</Table.Head>
                  <Table.Head>识别到的主要内容</Table.Head>
                  <Table.Head class="privacy-hits-head">替换处数</Table.Head>
                  <Table.Head class="privacy-toggle-head">
                    <span class="sr-only">展开详情</span>
                  </Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {#each stats.rows as row (row.id)}
                  {#if row.privacy}
                    {@const expanded = openID === row.id}
                    {@const weights = Object.entries(row.privacy.kinds).sort(
                      (a, b) => b[1] - a[1],
                    )}
                    {@const shownKinds = weights.slice(0, 3)}
                    {@const remainingKinds = weights.length - shownKinds.length}
                    {@const target = recordTarget(row)}
                    <Table.Row
                      class={`privacy-record-row${expanded ? " privacy-row-open" : ""}`}
                      data-privacy-record-id={row.id}
                      onclick={(event) => toggleFromRow(event, row.id)}
                    >
                      <Table.Cell>
                        <div class="privacy-time-cell">
                          <strong>{date(row.startedAt)}</strong>
                          <small>{dayLabel(row.startedAt)}</small>
                        </div>
                      </Table.Cell>
                      <Table.Cell>
                        <span
                          class:privacy-result-blocked={row.privacy.blocked}
                          class="privacy-result"
                        >
                          <span class="privacy-status-dot" aria-hidden="true"></span>
                          {row.privacy.blocked ? "已拦截" : "已脱敏"}
                        </span>
                      </Table.Cell>
                      <Table.Cell>
                        <div class="privacy-model-cell">
                          <Hint overflowOnly text={modelName(row)}>
                            {#snippet children(hintProps)}
                              <strong {...hintProps}>{modelName(row)}</strong>
                            {/snippet}
                          </Hint>
                          <Hint overflowOnly text={modelID(row)}>
                            {#snippet children(hintProps)}
                              <small {...hintProps}>{modelID(row)}</small>
                            {/snippet}
                          </Hint>
                        </div>
                      </Table.Cell>
                      <Table.Cell>
                        <Hint overflowOnly text={target.providerName}>
                          {#snippet children(hintProps)}
                            <span {...hintProps} class="privacy-provider-name">
                              {target.providerName}
                            </span>
                          {/snippet}
                        </Hint>
                      </Table.Cell>
                      <Table.Cell>
                        <div class="privacy-kinds-copy">
                          {#each shownKinds as [kind, count], index}
                            {#if index > 0}
                              <span class="privacy-kind-separator" aria-hidden="true">·</span>
                            {/if}
                            <span class="privacy-kind-item">
                              {privacyLabel(kind)} <strong>{number(count)}</strong>
                            </span>
                          {/each}
                          {#if remainingKinds > 0}
                            <span class="privacy-kinds-more">另有 {remainingKinds} 类</span>
                          {/if}
                        </div>
                      </Table.Cell>
                      <Table.Cell class="privacy-count-cell">
                        {#if row.privacy.blocked}
                          <span class="privacy-count-dash" aria-label="未替换">—</span>
                        {:else}
                          <strong>{number(row.privacy.hits)}</strong><small>处</small>
                        {/if}
                      </Table.Cell>
                      <Table.Cell class="privacy-toggle-cell">
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`${expanded ? "收起" : "展开"} ${modelName(row)} 的脱敏详情`}
                          aria-expanded={expanded}
                          aria-controls={`privacy-detail-${row.id}`}
                          onclick={() => toggle(row.id)}
                        >
                          <ChevronDown
                            class={`privacy-chevron${expanded ? " privacy-chevron-open" : ""}`}
                            aria-hidden="true"
                          />
                        </Button>
                      </Table.Cell>
                    </Table.Row>
                    {#if expanded}
                      <Table.Row class="privacy-detail-row">
                        <Table.Cell colspan={7} class="privacy-detail-cell">
                          <div id={`privacy-detail-${row.id}`}>
                            <PrivacyRecordDetail record={row} />
                          </div>
                        </Table.Cell>
                      </Table.Row>
                    {/if}
                  {/if}
                {/each}
              </Table.Body>
            </Table.Root>
          </div>
        {:else}
          <div class="privacy-empty-wrap">
            <Empty.Root>
              <Empty.Media>
                <ShieldCheck class="size-4" aria-hidden="true" />
              </Empty.Media>
              <Empty.Title>这个时间范围内没有脱敏记录</Empty.Title>
              <Empty.Description>
                切换日期范围，或在 Vela 处理需要脱敏的请求后再刷新。
              </Empty.Description>
            </Empty.Root>
          </div>
        {/if}

        <footer class="privacy-footer">
          <span>共 {number(stats.total)} 条记录</span>
          <nav class="privacy-pagination" aria-label="脱敏记录分页">
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="上一页"
              disabled={loading || page <= 1}
              onclick={() => turn(page - 1)}
            >
              <ChevronLeft aria-hidden="true" />
            </Button>
            <span class="privacy-page-count" role="status">
              {stats.total ? page : 0} / {stats.total ? pages : 0}
            </span>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label="下一页"
              disabled={loading || page >= pages}
              onclick={() => turn(page + 1)}
            >
              <ChevronRight aria-hidden="true" />
            </Button>
          </nav>
        </footer>
      </section>
    {/if}
  </div>
</div>
