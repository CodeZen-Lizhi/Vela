import type { Pricing } from "$lib/generated/mygo";

/** 与创建校验一致，按类型接受已有替代计价方式。显式零价有效，缺失维度保持未知。 */
export function pricingReady(kind: string, pricing: Pricing): boolean {
  const keys = new Set(pricing.base.filter(rate => Number.isFinite(rate.price) && rate.price >= 0).map(rate => rate.key));
  const tokenPair = keys.has("input") && keys.has("output");
  switch (kind) {
    case "chat": return tokenPair;
    case "vector": return keys.has("input") || keys.has("per_request");
    case "image": return keys.has("per_image") || keys.has("image_output") || pricing.images.length > 0 || tokenPair;
    case "video": return keys.has("per_second") || pricing.videos.length > 0 || tokenPair;
    default: return false;
  }
}

/** 基础价的常驻输入项仅用于展示；未填写的占位项不会进入提交数据。 */
export function primaryKeys(kind: string): string[] {
  switch (kind) {
    case "chat": return ["input", "output", "cache_read", "cache_write"];
    case "vector": return ["input"];
    case "image": return ["per_image"];
    case "video": return ["per_second"];
    default: return [];
  }
}
