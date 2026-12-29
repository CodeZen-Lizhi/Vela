import assert from "node:assert/strict";
import { test } from "node:test";
import { modelInitial, priceBasis, tokens } from "./display.ts";

/** 在线模型沿用来源首字母，手动模型使用显示名称首字母且不再显示“手”。 */
test("模型头像首字母区分在线来源与手动模型", () => {
  assert.equal(modelInitial("GPT-6.1 Sol", "OpenAI"), "O");
  assert.equal(modelInitial("DeepSeek V4.1 Flash", "手动创建", true), "D");
  assert.equal(modelInitial("", "手动创建", true), "M");
});

/** 媒体和按次价格已在维度中标明单位，混合计价只给 Token 维度补充单位。 */
test("价格摘要按实际维度显示一次单位", () => {
  const input = { key: "input", unit: "million_tokens" };
  const request = { key: "per_request", unit: "request" };
  assert.equal(priceBasis([input, { key: "output", unit: "million_tokens" }]), "输入 / 输出 · 百万 Token");
  assert.equal(priceBasis([{ key: "per_image", unit: "image" }]), "每张图片");
  assert.equal(priceBasis([{ key: "per_second", unit: "second" }]), "每秒视频");
  assert.equal(priceBasis([request]), "每次请求");
  assert.equal(priceBasis([input, request]), "输入（百万 Token） / 每次请求");
});

/** 上下文与阶梯价格共用十进制紧凑单位。 */
test("模型 Token 上限保留到两位小数", () => {
  assert.equal(tokens(128000), "128K");
  assert.equal(tokens(1048576), "1.05M");
});
