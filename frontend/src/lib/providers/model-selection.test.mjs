import assert from "node:assert/strict";
import { test } from "node:test";
import { filterModels, updateSelection, updateSpecified } from "./model-selection.ts";

test("搜索名称或调用 ID 并按类型过滤，全选和取消仅修改可见项", () => {
  const models = [
    { id: "a", name: "Alpha", modelName: "Embed-A", kind: "vector" },
    { id: "b", name: "beta", modelName: "Embed-B", kind: "vector" },
    { id: "c", name: "Alpha Chat", modelName: "Chat-C", kind: "chat" },
  ];
  assert.deepEqual(filterModels(models, " ALPHA ", "vector"), [models[0]]);
  assert.deepEqual(filterModels(models, "alpha", "all"), [models[0], models[2]]);
  const ids = filterModels(models, "embed-", "vector").map((item) => item.id);
  const all = updateSelection(["c", "a"], true, ids);
  assert.deepEqual(all, ["c", "a", "b"]);
  assert.deepEqual(updateSelection(all, false, ids), ["c"]);
});

test("清空或取消最后一个指定模型仍为零权限", () => {
  assert.deepEqual(updateSpecified(["a"], false, ["a"]), { allModels: false, modelIds: [] });
  assert.deepEqual(updateSpecified(["b", "c"], false, ["b", "c"]), { allModels: false, modelIds: [] });
});
