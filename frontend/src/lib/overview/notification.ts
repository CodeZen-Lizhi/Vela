import type { AttentionItem } from "./attention.svelte";

/** 每个新事件单独生成通知，重复出现的同一事件只投递一次。 */
export function attentionNotices(previous: AttentionItem[], current: AttentionItem[]) {
  const known = new Set(previous.map(item => item.id));
  const notices: { title: string; body: string }[] = [];
  for (const item of current) {
    if (known.has(item.id)) continue;
    known.add(item.id);
    const rate = item.kind.startsWith("rate-");
    const title = item.zeroRate ? `倍率降至零 · ${item.detail}` : rate ? `${item.title} · ${item.detail}` : item.title;
    const path = item.path.replace(/\s+/g, " ").trim();
    // 健康异常的上游错误原文不展示在锁屏上。
    const detail = rate || item.kind === "health" ? "" : ` · ${item.detail}`;
    notices.push({ title, body: path + detail });
  }
  return notices;
}
