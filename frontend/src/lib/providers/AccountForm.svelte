<script lang="ts">
  import * as Alert from "$lib/components/ui/alert";
  import { onMount, untrack } from "svelte";
  import { Button } from "$lib/components/ui/button";
  import * as Field from "$lib/components/ui/field";
  import { VelaService, type ProviderAccount, type ProviderAccountDraft, type ProviderAccountValidation } from "$lib/generated/mygo";
  import QueryConnection from "./QueryConnection.svelte";
  import SubscriptionSummary from "./SubscriptionSummary.svelte";
  import { defaultQueryConfig, queryConfigDraft } from "./query-defaults";

  /** 独立维护供应商默认连接草稿；「保存」零网络，「保存并同步」先保存再异步同步，「测试余额」只显示临时结果。 */
  let { providerID, baseURL, notify, onclose, onupdated, onbusy }: {
    /** 当前供应商稳定身份。 */
    providerID: string;
    /** 新连接默认使用的供应商服务地址。 */
    baseURL: string;
    /** 父页面轻量操作反馈。 */
    notify: (message: string) => void;
    /** 取消或保存成功后关闭父对话框。 */
    onclose: () => void;
    /** 重读父页面的本地账户与 Key 状态。 */
    onupdated: () => Promise<void>;
    /** 读取和保存期间保护关闭入口；测试余额期间允许离开，不应用迟到结果。 */
    onbusy?: (busy: boolean) => void;
  } = $props();
  /** 旧月配额与签到字段兼容保留，不在弹窗编辑；validationId 固定空串不绑定测试余额。 */
  let draft = $state<ProviderAccountDraft>({ config: defaultQueryConfig(untrack(() => baseURL)), monthlyQuota: 0, checkin: false, validationId: "" });
  /** 已保存账户只用于初始化草稿与读取已保存现金/积分明细，临时测试不覆盖它。 */
  let account = $state<ProviderAccount | null>(null);
  /** 完成读取后才能编辑，避免空草稿覆盖旧配置。 */
  let loading = $state(true);
  /** 当前前台操作；保存并同步的后续上游查询在后台异步执行，不占用弹窗。 */
  let pending = $state<"validate" | "save" | "save-sync" | null>(null);
  /** 本地保存进行中时锁定弹窗关闭。 */
  const saving = $derived(pending === "save" || pending === "save-sync");
  /** 本地读取、保存或无法执行测试时的错误。 */
  let error = $state("");
  /** 最近一次临时测试余额结果。 */
  let validation = $state<ProviderAccountValidation | null>(null);
  /** 将反馈绑定到测试时的完整输入；任何修改都会使该临时结果失效。 */
  let validatedFingerprint = $state("");
  /** 组件卸载后停止前台反馈。 */
  let active = true;
  /** 临时反馈只对当前输入生效。 */
  const feedbackCurrent = $derived(validation !== null && validatedFingerprint === fingerprint());

  $effect(() => { onbusy?.(loading || saving); });
  $effect(() => {
    if (validation && validatedFingerprint !== fingerprint()) {
      releaseValidation(validation.id);
      validation = null;
    }
  });
  onMount(() => {
    void load();
    return () => { active = false; releaseValidation(validation?.id ?? ""); onbusy?.(false); };
  });

  /** 释放临时测试引用；清理失败不影响已保存配置。 */
  function releaseValidation(id: string): void {
    if (id) void VelaService.discardProviderAccountValidation(providerID, id).catch(() => undefined);
  }
  /** 只读本地配置，打开弹窗不触发上游查询；未配置时默认选中 Sub2API。 */
  async function load(): Promise<void> {
    loading = true; error = "";
    try {
      const result = await VelaService.providerAccount(providerID);
      if (!active) return;
      account = result;
      draft = {
        config: result.config.mode
          ? { ...result.config, baseUrl: result.config.baseUrl || baseURL, method: result.config.method || "GET", currency: result.config.currency || "USD" }
          : defaultQueryConfig(baseURL),
        monthlyQuota: result.monthlyQuota,
        checkin: result.checkin,
        validationId: "",
      };
    } catch (cause) { if (active) error = String(cause); }
    finally { if (active) loading = false; }
  }
  /** 指纹仅用于使界面临时结果失效，不向后端发送或记录凭据。 */
  function fingerprint(): string { return JSON.stringify($state.snapshot(draft)); }
  /** 测试余额：只查当前草稿余额并在弹窗内展示，不保存配置、不写正式余额、不同步 Key。 */
  async function validate(): Promise<void> {
    if (pending !== null || loading || !account) return;
    releaseValidation(validation?.id ?? ""); validation = null;
    pending = "validate"; error = "";
    const currentFingerprint = fingerprint();
    try {
      const result = await VelaService.validateProviderAccount(providerID, { ...draft, config: queryConfigDraft(draft.config), validationId: "" });
      if (!active) { releaseValidation(result.id); return; }
      if (fingerprint() !== currentFingerprint) { releaseValidation(result.id); return; }
      validatedFingerprint = currentFingerprint;
      validation = result;
    } catch (cause) { if (active) error = `测试余额未完成：${String(cause)}`; }
    finally { if (active) pending = null; }
  }
  /** 提交账户表单；andSync=true 时走保存并同步，成功后立即关闭弹窗。 */
  async function submitForm(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    await submit(false);
  }
  async function submit(andSync: boolean): Promise<void> {
    if (pending !== null || loading || !account) return;
    pending = andSync ? "save-sync" : "save"; error = "";
    const payload: ProviderAccountDraft = { ...draft, config: queryConfigDraft(draft.config), validationId: "" };
    try {
      if (andSync) {
        await VelaService.saveProviderAccountAndSync(providerID, payload);
      } else {
        await VelaService.saveProviderAccount(providerID, payload);
      }
      if (!active) return;
      validation = null;
      notify(andSync ? "配置已保存，正在后台同步余额及受影响的上游信息" : "账户配置已保存");
      void onupdated().catch((cause) => notify(`配置已保存，但列表更新失败：${String(cause)}`));
      onclose();
    } catch (cause) {
      if (active) error = `保存失败：${String(cause)}`;
    } finally {
      if (active) pending = null;
    }
  }
  /** 测试余额中允许关闭；卸载后迟到结果不再应用。 */
  function close(): void { if (!loading && !saving) onclose(); }
  /** 余额明细只在有真实值时显示。 */
  function detailText(cash: number | null | undefined, points: number | null | undefined): string {
    const parts: string[] = [];
    if (cash !== null && cash !== undefined) parts.push(`现金 ${cash.toFixed(2)}`);
    if (points !== null && points !== undefined) parts.push(`积分 ${points.toFixed(2)}`);
    return parts.join(" · ");
  }
</script>

<form class="account-form" onsubmit={submitForm} aria-busy={loading || saving}>
  {#if loading}<p class="status" role="status">正在读取账户配置…</p>{/if}
  {#if account}
    <Field.Set disabled={loading || saving} class="min-w-0 min-h-0 flex-1 overflow-hidden"><Field.Group class="min-h-0 flex-1">
      <QueryConnection bind:value={draft.config} scrollable />
    </Field.Group></Field.Set>
  {/if}
  <div class="account-action-area">
    {#if feedbackCurrent && validation}
      <p class="status" class:failed={validation.balance.status.state !== "success"} role="status">
        {#if validation.balance.status.state === "success"}
          临时测试结果：{validation.balance.currency} {validation.balance.amount?.toFixed(2)}{#if detailText(validation.balance.cash, validation.balance.points)}（{detailText(validation.balance.cash, validation.balance.points)}）{/if}。未写入正式余额，保存后才生效。
        {:else}测试失败：{validation.balance.status.error || "无法查询余额"}。仍可保存配置，稍后再刷新。{/if}
      </p>
    {:else if account?.balance.amount !== null && account?.balance.amount !== undefined}
      <p class="saved-balance" role="note">当前已保存余额：{account.balance.currency} {account.balance.amount.toFixed(2)}{#if detailText(account.balance.cash, account.balance.points)}（{detailText(account.balance.cash, account.balance.points)}）{/if}</p>
      {#if account.balance.subscription}<SubscriptionSummary value={account.balance.subscription} />{/if}
    {/if}
    {#if error}<Alert.Root variant="inline-error"><Alert.Description>{error}</Alert.Description></Alert.Root>{/if}
    <footer>
      <Button type="button" variant="ghost" disabled={loading || saving} onclick={close}>取消</Button>
      {#if !account && !loading}
        <Button type="button" variant="outline" onclick={() => void load()}>重新读取</Button>
      {:else}
        <Button type="button" variant="outline" disabled={loading || pending !== null || !account} onclick={() => void validate()}>{pending === "validate" ? "正在测试…" : "测试余额"}</Button>
        <Button type="button" variant="outline" disabled={loading || pending !== null || !account} onclick={() => void submit(true)}>保存并同步</Button>
        <Button type="submit" disabled={loading || pending !== null || !account}>{saving ? "正在保存…" : "保存"}</Button>
      {/if}
    </footer>
  </div>
</form>

<style>
  .account-form { display: flex; flex-direction: column; gap: 18px; min-width: 0; min-height: 0; flex: 1; }
  .status { color: var(--positive); font-size: 12px; line-height: 1.6; }
  .status.failed { color: var(--destructive); }
  .saved-balance { font-size: 12px; color: var(--muted-foreground); }
  .account-action-area { flex-shrink: 0; display: flex; flex-direction: column; gap: 10px; padding-top: 14px; border-top: 1px solid var(--border); background: var(--background); }
  footer { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
</style>
