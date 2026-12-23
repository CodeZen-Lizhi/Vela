import { attentionNotices } from "./notification";
import { formatUSD } from "../currency.js";
import { events, VelaService, type AttentionSettings, type DashboardKey, type VerificationReport } from "$lib/generated/mygo";
import { isMyGo } from "mygo-runtime";
import { errorMessage } from "$lib/settings/sections";
import { time as verificationTime } from "$lib/verification/display";

/** 关注事项只陈述本地已保存事实，不触发查询上游或模型验证。 */
export interface AttentionItem {
  /** 稳定事项身份，倍率已读操作只作用于这一事件。 */
  id: string;
  /** 类别决定图标与语义色；path 定位调用链路，title 陈述结论，detail 展示对应事实。 */
  kind: "balance" | "difference" | "health" | "rate-up" | "rate-down";
  path: string; title: string; detail: string;
  /** 倍率变化的检测时间，Unix 毫秒；旧提醒缺失时显示时间未知。 */
  detectedAt?: number;
  /** 降至零时使用专门的通知标题，不依赖展示文字判断。 */
  zeroRate?: boolean;
}
/** 两次已知倍率之间的最近一次未读变化。 */
interface RateChange {
  /** 事件身份和前后倍率，零倍率有效。 */
  id: string; before: number; after: number;
  /** 观察到倍率前后值不同时的本机时间，旧事件可缺失。 */
  detectedAt?: number;
}
/** 本机 WebView 持久观察基线；不包含密钥和账户凭据。 */
interface Tracker {
  /** 组合身份到已知倍率、最近未读事件的映射。 */
  rates: Record<string, number>; changes: Record<string, RateChange>;
}

/** 与设置页同源的关注状态，由应用外壳持有，离开总览仍观察倍率。 */
export const attention = $state({
  preferences: null as AttentionSettings | null,
  items: [] as AttentionItem[], providerCount: 0, ready: false,
  notificationError: "", error: "", loaded: false,
});
/** 存储身份固定于本机配置；观察数据不随用量时间范围变化。 */
const storageKey = "vela-overview-rates-v1";
/** 当前观察器与只读事项缓存，写入失败时不改变已读状态。 */
let tracker: Tracker = { rates: {}, changes: {} };
let latestItems: AttentionItem[] = [];

/** 恢复存储时校验有限倍率、事件结构和已有的检测时间，损坏数据明确提示而非覆盖。 */
function restore(): void {
  const raw = localStorage.getItem(storageKey);
  if (!raw) return;
  const parsed: unknown = JSON.parse(raw);
  if (!parsed || typeof parsed !== "object" || !("rates" in parsed) || !("changes" in parsed)) throw new Error("倍率提醒记录格式无效");
  const { rates, changes } = parsed;
  if (!rates || typeof rates !== "object" || Array.isArray(rates) || !changes || typeof changes !== "object" || Array.isArray(changes)) throw new Error("倍率提醒记录格式无效");
  for (const value of Object.values(rates)) if (typeof value !== "number" || !Number.isFinite(value) || value < 0) throw new Error("倍率提醒记录格式无效");
  for (const value of Object.values(changes)) {
    if (!value || typeof value !== "object" || typeof value.id !== "string" || typeof value.before !== "number" || typeof value.after !== "number" || !Number.isFinite(value.before) || !Number.isFinite(value.after) || value.before < 0 || value.after < 0) throw new Error("倍率提醒记录格式无效");
    if ("detectedAt" in value && (typeof value.detectedAt !== "number" || !Number.isFinite(new Date(value.detectedAt).getTime()))) throw new Error("倍率提醒检测时间无效");
  }
  tracker = { rates: rates as Tracker["rates"], changes: changes as Tracker["changes"] };
}

/** 仅写入成功后更新内存观察基线，失败保留可重试状态。 */
function persist(next: Tracker): void {
  localStorage.setItem(storageKey, JSON.stringify(next));
  tracker = next;
}

/** 将当前偏好应用到既有事实，关闭提醒不关闭任何采集。 */
function filterItems(items: AttentionItem[], preferences: AttentionSettings): AttentionItem[] {
  return items.filter(item => preferences[item.kind.startsWith("rate-") ? "rate" : item.kind as "balance" | "difference" | "health"]);
}

/** 丢弃晚到的旧快照，避免并发刷新把倍率变化反向重放。 */
let revision = 0;

/** 读取启用调用链和当前结果，首次倍率只建基线，检测到变化时记录时间；未知、停用或删除后清除该身份。 */
export async function refreshAttention(): Promise<void> {
  const version = ++revision;
  const [settings, dashboard, verification] = await Promise.all([VelaService.settings(), VelaService.providerDashboard(), VelaService.verification()]);
  if (version !== revision) return;
  const snapshot = dashboard.snapshot;
  const latestReports = new Map<string, VerificationReport>();
  for (const report of verification.reports) {
    const id = JSON.stringify([report.target.providerId, report.target.keyId, report.target.modelId]);
    const latest = latestReports.get(id);
    if (!latest || report.time > latest.time) latestReports.set(id, report);
  }
  const items: AttentionItem[] = [];
  const next: Tracker = { rates: {}, changes: {} };
  const knownKeys: { key: DashboardKey; providerID: string; path: string }[] = [];
  let ready = false;
  for (const summary of snapshot.providers.filter(item => item.provider.enabled)) {
    const provider = summary.provider;
    const keys = dashboard.keys[provider.id] ?? [];
    const models = (dashboard.models[provider.id] ?? []).filter(model => model.enabled);
    const active = [];
    for (const key of keys) {
      const permissions = key.allModels ? null : new Set(dashboard.permissions[key.id] ?? []);
      const permitted = permissions ? models.filter(model => permissions.has(model.modelId)) : models;
      if (permitted.length) active.push({ key, models: permitted });
    }
    if (!active.length) continue;
    ready = true;
    if (dashboard.accountErrors[provider.id]) throw new Error(dashboard.accountErrors[provider.id]);
    const balance = dashboard.accounts[provider.id];
    // 美元阈值不能直接比较人民币或积分，保持原币种事实。
    if (balance && balance.amount !== null && balance.currency === "USD" && balance.amount < settings.attention.balanceThreshold) {
      items.push({ id: `balance:${provider.id}`, kind: "balance", path: provider.name, title: "供应商余额不足", detail: `余额 ${formatUSD(balance.amount)} · 低于 ${formatUSD(settings.attention.balanceThreshold)}` });
    }
    if (summary.health.state !== "normal") {
      const state = { degraded: "降级", abnormal: "异常", circuit: "熔断", unavailable: "不可用" }[summary.health.state];
      items.push({ id: `health:${provider.id}`, kind: "health", path: provider.name, title: "供应商健康异常", detail: summary.health.reason || state });
    }
    for (const { key, models } of active) {
      const path = `${provider.name} / ${key.name}`;
      knownKeys.push({ key, path, providerID: provider.id });
      for (const model of models) {
        const latest = latestReports.get(JSON.stringify([provider.id, key.id, model.modelId]));
        // 关注项只显示报告完成时间；通用置信度说明属于报告诊断，不重复到总览。
        if (latest?.conclusion === "difference" && latest.state === "complete") items.push({ id: `difference:${latest.id}`, kind: "difference", path: `${path} / ${model.name}`, title: "模型验证存在差异", detail: `最近检测 ${latest.time ? verificationTime(latest.time) : "时间未知"}` });
      }
    }
  }
  for (const { key, path, providerID } of knownKeys) {
    if (key.multiplier === null) continue;
    const id = JSON.stringify([providerID, key.id]);
    next.rates[id] = key.multiplier;
    const before = tracker.rates[id];
    const change = before !== undefined && before !== key.multiplier ? { id: crypto.randomUUID(), before, after: key.multiplier, detectedAt: Date.now() } : tracker.changes[id];
    if (change) {
      next.changes[id] = change;
      items.push({ id: change.id, zeroRate: change.after === 0, kind: change.after > change.before ? "rate-up" : "rate-down", path, detectedAt: change.detectedAt, title: `Key 倍率${change.after > change.before ? "升高" : "降低"}`, detail: `${change.before}× → ${change.after}×` });
    }
  }
  persist(next);
  // 首次只建立基线，关闭期间的事项和已有未读都不补发。
  const notices = attention.loaded && settings.attention.systemNotifications
    ? attentionNotices(latestItems, filterItems(items, settings.attention)) : [];
  latestItems = items;
  attention.preferences = settings.attention;
  attention.items = filterItems(items, settings.attention);
  attention.providerCount = snapshot.providers.length;
  attention.ready = ready;
  attention.loaded = true;
  attention.error = "";
  if (notices.length) attention.notificationError = "";
  for (const notice of notices) {
    try {
      await VelaService.notifyAttention(notice.title, notice.body);
    } catch (cause) {
      attention.notificationError = errorMessage(cause);
    }
  }
}

/** 倍率已读先持久化，失败保留当前事项并显示原因。 */
export function markRateRead(id: string): void {
  try {
    const changes = Object.fromEntries(Object.entries(tracker.changes).filter(([, change]) => change.id !== id));
    persist({ rates: tracker.rates, changes });
    latestItems = latestItems.filter(item => item.id !== id);
    attention.items = attention.items.filter(item => item.id !== id);
    attention.error = "";
  } catch (cause) { attention.error = `无法保存已读状态：${errorMessage(cause)}`; }
}

/** 设置编辑器保存成功后立即应用同一份偏好，不等待下轮刷新。 */
export function applyAttentionPreferences(preferences: AttentionSettings): void {
  revision++;
  attention.notificationError = "";
  attention.preferences = preferences;
  attention.items = filterItems(latestItems, preferences);
}

/** 应用生命周期内持续读本地状态；由应用后台刷新事件驱动，离开页面不会丢基线。 */
export function observeAttention(): () => void {
  if (!isMyGo()) return () => {};
  let stopped = false, running = false, pending = false;
  let storageValid = true;
  try { restore(); } catch (cause) { storageValid = false; attention.error = `无法读取倍率提醒记录：${errorMessage(cause)}`; }
  /** 串行应用刷新事件，卸载后停止读取。 */
  const poll = async (): Promise<void> => {
    if (stopped || !storageValid) return;
    if (running) { pending = true; return; }
    running = true;
    try { await refreshAttention(); } catch (cause) { attention.error = `关注事项更新失败：${errorMessage(cause)}`; }
    finally {
      running = false;
      if (!stopped) {
        if (pending) { pending = false; void poll(); }
      }
    }
  };
  /** 启动或窗口恢复时同步本地状态。 */
  const visible = (): void => { void poll(); };
  document.addEventListener("visibilitychange", visible);
  const unsubscribeVisible = events.windowVisible.on(visible);
  const unsubscribeBackground = events.localRefreshCompleted.on(scope => { if (scope === "overview") visible(); });
  const unsubscribeAccounts = events.providerAccountsRefreshed.on(visible);
  void poll();
  return () => { unsubscribeVisible(); unsubscribeAccounts(); stopped = true; unsubscribeBackground(); document.removeEventListener("visibilitychange", visible); };
}
