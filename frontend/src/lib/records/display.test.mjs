import assert from "node:assert/strict";
import { test } from "node:test";
import { emptyQuery, matches, transports } from "./display.ts";

/** WebSocket 使用独立客户端传输筛选；旧记录继续按原 stream 标记兼容。 */
test("WebSocket 不冒充 HTTP 流式，旧记录传输仍兼容", () => {
  const query = emptyQuery();
  query.transports = ["websocket"];
  assert.equal(matches({ stream: true, transport: "websocket" }, query), true);
  assert.equal(matches({ stream: true }, query), false);
  query.transports = ["stream"];
  assert.equal(matches({ stream: true, transport: "websocket" }, query), false);
  assert.equal(matches({ stream: true }, query), true);
  assert.ok(transports.some((value) => value.value === "websocket" && value.label === "WebSocket"));
});

/** 仅列表使用六位美元格式，小额费用不丢失精度，未知与免费区分。 */
test("使用记录金额固定六位小数，其他页面仍使用两位", async () => {
  const { recordMoney, money } = await import("./display.ts");
  assert.equal(recordMoney(350.87), "$350.870000");
  assert.equal(recordMoney(349.03), "$349.030000");
  assert.equal(recordMoney(0.0000014), "$0.000001");
  assert.equal(recordMoney(0), "$0.000000");
  assert.equal(recordMoney(null), "—");
  assert.equal(recordMoney(undefined), "—");
  assert.equal(money(350.87), "$350.87");
});

/** 本地冷却旧摘要没有供应商时，展示已知阻断身份，不展示未参与准入的候选。 */
test("本地拦截显示阻断供应商及 Key，旧记录摘要缺失仍可读", async () => {
  const { recordTarget } = await import("./display.ts");
  const row={state:"local",providerName:"",keyName:"",candidates:[
    {providerName:"未使用供应商",keyName:"未使用 Key",reason:""},
    {providerName:"Vela",keyName:"Key A",reason:"冷却"},
    {providerName:"Vela",keyName:"Key B",reason:"熔断"},
    {providerName:"Magpie",keyName:"Key C",reason:"冷却"},
  ]};
  assert.deepEqual(recordTarget(row),{providerName:"Vela、Magpie",keyName:"Key A、Key B、Key C"});
  assert.deepEqual(recordTarget({...row,state:"success",providerName:"执行供应商",keyName:"执行 Key"}),{providerName:"执行供应商",keyName:"执行 Key"});
  assert.deepEqual(recordTarget({state:"local",candidates:[]}),{providerName:"—",keyName:"—"});
});

/** 网络详情采用十进制字节单位，保留小请求和真实零字节，缺失计时不显示成零。 */
test("请求体大小与网络阶段耗时区分实际值和未采集值", async () => {
  const { requestSize, duration } = await import("./display.ts");
  assert.equal(requestSize(0), "0 B");
  assert.equal(requestSize(999), "999 B");
  assert.equal(requestSize(12_340), "12.34 KB");
  assert.equal(requestSize(8_230_000), "8.23 MB");
  assert.equal(duration(0), "0 ms");
  assert.equal(duration(null), "—");
});

/** 活跃行可乱序收尾，筛选条件可能变化或行已清理时，交回原快照查询。 */
test("活跃请求按身份收尾，保留页内顺序与历史行", async () => {
  const { mergeActiveRows } = await import("./display.ts");
  const rows = [{ id: "a", state: "active" }, { id: "b", state: "success" }, { id: "c", state: "active" }];
  const updates = [{ id: "c", state: "active" }, { id: "a", state: "success", standardCost: 1.2 }];
  const q = emptyQuery();
  const next = mergeActiveRows(rows, updates, q);
  assert.deepEqual(next, [updates[1], rows[1], updates[0]]);
  assert.equal(next[1], rows[1]);
  assert.equal(rows[0].state, "active");
  assert.equal(mergeActiveRows(rows, [], q), null);
  for (const filter of [{ states: ["active"] }, { providerId: "p" }, { executions: ["retry"] }, { search: "abc" }]) {
    assert.equal(mergeActiveRows(rows, updates, { ...q, ...filter }), null);
  }
});

/** 列表按身份汇总阻断范围，重名 Key 仍保留所属供应商，未参与准入的候选不计。 */
test("未发上游的列表摘要区分单 Key、同供应商、多供应商及旧记录", async () => {
  const { listTarget } = await import("./display.ts");
  const row = { state: "local", providerName: "旧供应商", keyName: "旧 Key" };
  const a = { providerId: "p1", providerName: "甲", keyId: "a", keyName: "主", reason: "冷却" };
  const b = { ...a, keyId: "b", keyName: "备" };
  const c = { ...a, providerId: "p2", providerName: "乙", keyId: "c" };
  assert.deepEqual(listTarget(row), { providerName: "旧供应商", keyName: "旧 Key" });
  assert.deepEqual(listTarget({ ...row, candidates: [a, { ...c, reason: "" }] }), { providerName: "甲", keyName: "主" });
  assert.deepEqual(listTarget({ ...row, candidates: [a, b, a] }), {
    providerName: "甲", keyName: "2 个 Key 均被跳过", hint: "甲 / 主、甲 / 备",
  });
  assert.deepEqual(listTarget({ ...row, candidates: [a, b, c] }), {
    providerName: "2 个供应商均不可用", keyName: "3 个 Key 均被跳过", hint: "甲 / 主、甲 / 备、乙 / 主",
  });
  assert.deepEqual(listTarget({ ...row, state: "failed", candidates: [a, b, c] }), { providerName: "旧供应商", keyName: "旧 Key" });
});
