import assert from "node:assert/strict";
import { test } from "node:test";
import { pricingReady } from "./pricing-ready.ts";
import { suggestModel } from "./model-suggestion.ts";

/** 默认对话报价要求一对明确价格，免费与未知不能互换。 */
test("对话价格必须同时存在输入、输出", () => {
  const pricing = { base: [{ key: "input", price: 0 }] };
  assert.equal(pricingReady("chat", pricing), false);
  pricing.base.push({ key: "output", price: 0 });
  assert.equal(pricingReady("chat", pricing), true);
  pricing.base[1].price = NaN;
  assert.equal(pricingReady("chat", pricing), false);
});

/** 非对话类型允许已有的按次、按图片档位和按视频秒数计费。 */
test("按模型种类判断价格完整性", () => {
  const pricing = { base: [{ key: "per_request", price: 1 }], images: [{ price: 1 }], videos: [] };
  assert.equal(pricingReady("vector", pricing), true);
  assert.equal(pricingReady("image", pricing), true);
  assert.equal(pricingReady("video", pricing), false);
  pricing.base.push({ key: "per_second", price: 0 });
  assert.equal(pricingReady("video", pricing), true);
});

/** 品牌只从已知系列推断。 */
test("手动输入时生成展示建议", () => {
  assert.deepEqual(suggestModel("openai/gpt-x-preview"), {name: "GPT X Preview", brandId: "openai"});
  assert.deepEqual(suggestModel("my-custom-model"), {name: "My Custom Model", brandId: ""});
});
