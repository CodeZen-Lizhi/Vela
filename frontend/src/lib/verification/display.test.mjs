import assert from "node:assert/strict";
import test from "node:test";
import { diagnosis } from "./display.ts";

test("验证诊断翻译有效样本数、排名和数字要求，保留未知诊断", () => {
  assert.equal(diagnosis("Received 2/3 valid samples. Three valid samples are required."), "本轮仅收到 2 / 3 条有效样本，未满足评分所需的 3 条有效样本。");
  assert.equal(diagnosis("Ranked 1 valid sample. Confidence requires three valid samples."), "已根据 1 条有效样本生成候选排名；计算置信度需要完整的 3 条有效样本。");
  assert.equal(diagnosis("Too few valid numbers: 10; need at least 83."), "仅收到 10 个有效数字，至少需要 83 个。");
  assert.equal(diagnosis("Upstream timeout"), "等待上游响应超时。");
  assert.equal(diagnosis("Unexpected diagnostic"), "Unexpected diagnostic");
  assert.equal(diagnosis("网络连接失败"), "网络连接失败");
});
