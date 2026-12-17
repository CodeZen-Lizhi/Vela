import type { Comparison } from "$lib/generated/mygo";
import { privacyGroups } from "$lib/settings/privacy";

/** 原值接口使用对照序号和该条中的替换序号，不能使用排序后的界面位置。 */
export type Location = {
  index: number;
  ordinal: number;
  kind: string;
  alias: string;
  key: string;
};

/** 自定义规则统一放在内置类型后，名称由设置页词典解析。 */
export const categories = [...privacyGroups, { key: "custom", title: "自定义规则", labels: {} }];

/** 与隐私设置共用分类。 */
export function category(kind: string) {
  return privacyGroups.find(group => Object.hasOwn(group.labels, kind))?.key ?? "custom";
}

/** 只索引已保存的替换，保留消息正文顺序与同一代号的全部可跳转位置。 */
export function navigation(items: Comparison[]) {
  const kinds = new Map<string, Map<string, Location[]>>();
  let preferred: Location | undefined;
  let best = -1;
  let count = 0;
  const messages = items.map((item, index) => {
    let ordinal = 0;
    const parts = item.parts.map(part => {
      if (!part.kind) return { text: part.text ?? "", hit: undefined };
      const kind = part.kind;
      const alias = part.alias ?? "";
      const key = alias || `${index}:${ordinal}`;
      const hit = { index, ordinal: ordinal++, kind, alias, key };
      const values = kinds.get(kind) ?? new Map<string, Location[]>();
      const positions = values.get(key) ?? [];
      positions.push(hit);
      values.set(key, positions);
      kinds.set(kind, values);
      // 同一优先级取最近一条消息中的首个位置。
      const score = (category(kind) === "secrets" ? 2 : 0) + Number(item.role === "user");
      if (score > best || (score === best && preferred?.index !== index)) {
        best = score;
        preferred = hit;
      }
      count++;
      return { text: "", hit };
    });
    return { ...item, index, parts, ordinal };
  });
  return { messages, kinds, count, preferred: preferred as Location | undefined };
}
