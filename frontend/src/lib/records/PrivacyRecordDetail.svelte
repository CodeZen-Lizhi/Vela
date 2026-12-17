<script lang="ts">
  import {
    Eye,
    EyeOff,
    Info,
    LoaderCircle,
    RefreshCw,
    ShieldAlert,
    ShieldCheck,
  } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button";
  import {
    VelaService,
    type ComparisonPart,
    type PrivacyTrace,
    type RecordsRecord,
  } from "$lib/generated/mygo";
  import { privacyLabel } from "$lib/settings/privacy";
  import { errorMessage } from "$lib/settings/sections";
  import { number } from "./display";

  /** 单条脱敏记录的展开详情；关闭行后组件卸载，已显示的原值随之清除。 */
  let { record }: { record: RecordsRecord } = $props();

  let trace = $state<PrivacyTrace | null>(null);
  let loading = $state(true);
  let error = $state("");
  let retry = $state(0);
  let revealing = $state<Record<number, boolean>>({});
  let revealed = $state<Record<number, string[]>>({});
  let revealNotes = $state<Record<number, string>>({});
  let generation = 0;

  const blocked = $derived(Boolean(record.privacy?.blocked));
  const hits = $derived(record.privacy?.hits ?? 0);
  const kinds = $derived(
    Object.entries(record.privacy?.kinds ?? {}).sort((a, b) => b[1] - a[1]),
  );

  /** 按记录身份读取消息对照，切换或重试后忽略上一代响应。 */
  $effect(() => {
    const recordID = record.id;
    retry;
    const version = ++generation;
    trace = null;
    loading = true;
    error = "";
    revealing = {};
    revealed = {};
    revealNotes = {};
    void VelaService.privacyTrace(recordID)
      .then((next) => {
        if (version !== generation) return;
        trace = next;
        loading = false;
      })
      .catch((cause) => {
        if (version !== generation) return;
        error = errorMessage(cause);
        loading = false;
      });
    return () => {
      generation++;
    };
  });

  /** 同一替换在正文中的序号，用于对齐后端返回的原值数组。 */
  function replacementOrdinal(parts: ComparisonPart[], target: number): number {
    let ordinal = 0;
    for (let index = 0; index < target; index++) {
      if (parts[index]?.kind) ordinal++;
    }
    return ordinal;
  }

  /** 内存映射已清理的位置继续显示星号，不把空串误当成原值。 */
  function revealedValue(values: string[] | undefined, ordinal: number): string {
    return values?.[ordinal] || "***";
  }

  /** 用户主动显示或重新隐藏一条对照；原值只保存在本组件当前状态。 */
  async function toggleReveal(index: number): Promise<void> {
    if (revealing[index]) return;
    if (revealed[index]) {
      const next = { ...revealed };
      delete next[index];
      revealed = next;
      const notes = { ...revealNotes };
      delete notes[index];
      revealNotes = notes;
      return;
    }
    const version = generation;
    revealing = { ...revealing, [index]: true };
    revealNotes = { ...revealNotes, [index]: "" };
    try {
      const result = await VelaService.revealPrivacyComparison(record.id, index);
      if (version !== generation) return;
      if (result.available === 0) {
        const next = { ...revealed };
        delete next[index];
        revealed = next;
        revealNotes = {
          ...revealNotes,
          [index]: "原值已随本机会话清理，无法查看。",
        };
        return;
      }
      revealed = { ...revealed, [index]: result.values };
      if (result.missing > 0) {
        revealNotes = {
          ...revealNotes,
          [index]: "部分原值已随本机会话清理，仍以 *** 遮蔽。",
        };
      }
    } catch (cause) {
      if (version === generation) {
        revealNotes = { ...revealNotes, [index]: errorMessage(cause) };
      }
    } finally {
      if (version === generation) {
        const next = { ...revealing };
        delete next[index];
        revealing = next;
      }
    }
  }
</script>

<section
  class="privacy-detail-panel"
  class:privacy-detail-blocked={blocked}
  aria-label="脱敏详情"
>
  <header class="privacy-detail-head">
    <span class="privacy-detail-icon" aria-hidden="true">
      {#if blocked}<ShieldAlert />{:else}<ShieldCheck />{/if}
    </span>
    <div>
      <h3 class="privacy-detail-title">
        {blocked
          ? `识别到 ${number(hits)} 处敏感信息，请求已拦截`
          : `本次替换了 ${number(hits)} 处敏感信息`}
      </h3>
      <p class="privacy-detail-subtitle">
        {blocked
          ? "原始内容没有发给模型。"
          : "默认以 *** 遮蔽敏感值，实际发送时只包含对应代号。"}
        原值仅在本机会话仍保留时可临时查看。
      </p>
    </div>
  </header>

  <section class="privacy-message-section" aria-label="消息对照">
    <div class="privacy-section-heading">
      <h4>消息对照</h4>
      {#if trace?.state === "available" && trace.comparisons.length}
        <span>{trace.comparisons.length} 条替换片段</span>
      {/if}
    </div>

    {#if loading}
      <p class="privacy-detail-status" role="status">
        <LoaderCircle class="privacy-spin" aria-hidden="true" />
        正在读取消息对照…
      </p>
    {:else if error}
      <div class="privacy-detail-error" role="alert">
        <span>{error}</span>
        <Button variant="outline" size="sm" onclick={() => retry++}>
          <RefreshCw aria-hidden="true" />重试
        </Button>
      </div>
    {:else if trace?.state === "available" && trace.comparisons.length}
      {#if trace.truncated}
        <p class="privacy-truncated-note">内容较长，仅保留部分消息对照。</p>
      {/if}
      <ol class="privacy-comparisons">
        {#each trace.comparisons as item, index}
          {@const values = revealed[index]}
          {@const isRevealed = Boolean(values)}
          {@const isRevealing = Boolean(revealing[index])}
          <li class="privacy-comparison">
            <header class="privacy-comparison-head">
              <div class="privacy-comparison-identity">
                <strong>{item.label}</strong>
                <span>{item.field}</span>
              </div>
              <Button
                variant="text"
                size="inline"
                aria-label={isRevealed
                  ? `重新隐藏 ${item.label} 的原值`
                  : `显示 ${item.label} 的原值`}
                aria-expanded={isRevealed}
                aria-controls={`privacy-message-${record.id}-${index}`}
                disabled={isRevealing}
                onclick={() => toggleReveal(index)}
              >
                {#if isRevealing}
                  <LoaderCircle class="privacy-spin" aria-hidden="true" />读取中
                {:else if isRevealed}
                  <EyeOff aria-hidden="true" />重新隐藏
                {:else}
                  <Eye aria-hidden="true" />显示原值
                {/if}
              </Button>
            </header>
            <div
              class="privacy-comparison-grid"
              id={`privacy-message-${record.id}-${index}`}
            >
              <div class="privacy-message-pane">
                <span class="privacy-pane-label">脱敏前</span>
                <p class="privacy-message-text">
                  {#each item.parts as part, partIndex}
                    {#if part.kind}
                      {@const ordinal = replacementOrdinal(item.parts, partIndex)}
                      {#if isRevealed}
                        <mark class="privacy-original-value">{revealedValue(values, ordinal)}</mark>
                      {:else}
                        <mark class="privacy-masked-value">{part.masked || "***"}</mark>
                      {/if}
                    {:else}{part.text ?? ""}{/if}
                  {/each}
                </p>
              </div>
              <div class="privacy-message-pane privacy-sent-pane">
                <span class="privacy-pane-label">实际发送</span>
                {#if blocked}
                  <p class="privacy-blocked-value">请求已在发送前拦截，没有发给模型。</p>
                {:else}
                  <p class="privacy-message-text">
                    {#each item.parts as part}
                      {#if part.kind}
                        <span class="privacy-alias-value">{part.alias || "—"}</span>
                      {:else}{part.text ?? ""}{/if}
                    {/each}
                  </p>
                {/if}
              </div>
            </div>
            {#if revealNotes[index]}
              <p class="privacy-reveal-note" role="status">{revealNotes[index]}</p>
            {/if}
          </li>
        {/each}
      </ol>
    {:else if trace?.state === "expired"}
      <p class="privacy-detail-status">
        <Info aria-hidden="true" />正文消息对照已随保留期清理，无法查看具体内容。下方仍保留识别类型统计。
      </p>
    {:else if trace?.state === "none"}
      <p class="privacy-detail-status">
        <Info aria-hidden="true" />这条记录没有保存正文消息对照，可能只命中请求头或正文未采集。
      </p>
    {:else if trace?.state === "available"}
      <p class="privacy-detail-status">
        <Info aria-hidden="true" />这条记录没有可展示的正文替换片段。
      </p>
    {:else if trace?.state === "unavailable"}
      <div class="privacy-detail-status">
        <span><Info aria-hidden="true" />暂时无法读取消息对照。</span>
        <Button variant="text" size="inline" onclick={() => retry++}>
          <RefreshCw aria-hidden="true" />重试
        </Button>
      </div>
    {:else}
      <p class="privacy-detail-status">
        <Info aria-hidden="true" />暂无可展示的消息对照。
      </p>
    {/if}
  </section>

  {#if kinds.length}
    <section class="privacy-types" aria-label="识别类型与数量">
      <h4>识别类型与数量</h4>
      <div class="privacy-type-grid">
        {#each kinds as [kind, count]}
          <div class="privacy-type-row">
            <span>{privacyLabel(kind)}</span>
            <strong>{number(count)}<small>处</small></strong>
          </div>
        {/each}
      </div>
      <p class="privacy-detail-footnote">
        <Info aria-hidden="true" />数量按替换位置统计，同一个原值出现多次会分别计数。
      </p>
    </section>
  {/if}
</section>
