import test from "node:test";
import assert from "node:assert/strict";
import { attentionNotices } from "../frontend/src/lib/overview/notification.ts";

// 构造同批出现的供应商异常、普通降价和零倍率事件。
const health = {id:"health:p",kind:"health",path:"供应商",title:"供应商健康异常",detail:"上游错误原文"};
const drop = {id:"drop",kind:"rate-down",path:"供应商 / 分组",title:"Key 倍率降低",detail:"1× → 0.5×"};
const zero = {...drop,path:"另一家 / 分组",id:"zero",zeroRate:true,detail:"0.5× → 0×"};

test("同批三项生成三条独立通知，保留各自来源和倍率", () => {
  assert.deepEqual(attentionNotices([], [health, drop, zero]), [
    { title: "供应商健康异常", body: "供应商" },
    { title: "Key 倍率降低 · 1× → 0.5×", body: "供应商 / 分组" },
    { title: "倍率降至零 · 0.5× → 0×", body: "另一家 / 分组" },
  ]);
});

test("同批和跨刷新去重，恢复后再次发生可通知", () => {
  assert.deepEqual(attentionNotices([health, drop], [health, drop]), []);
  assert.deepEqual(attentionNotices([health], []), []);
  assert.equal(attentionNotices([], [health, health]).length, 1);
  assert.deepEqual(attentionNotices([drop], [drop, zero]), attentionNotices([], [zero]));
});
