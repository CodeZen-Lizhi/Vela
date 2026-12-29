import assert from "node:assert/strict";
import test from "node:test";
import { needsDiscardConfirmation, registerDraft } from "./dirty.ts";

test("离开设置前按各表单实时草稿确认，取消保留，保存或卸载后放行", () => {
  const leaving = () => needsDiscardConfirmation("设置", "模型验证");
  let proxyChanged = false;
  const removeProxy = registerDraft(() => proxyChanged);
  assert.equal(leaving(), false);
  proxyChanged = true;
  assert.equal(needsDiscardConfirmation("设置", "设置"), false);
  assert.equal(leaving(), true);
  assert.equal(leaving(), true);
  const removePort = registerDraft(() => true);
  proxyChanged = false;
  assert.equal(leaving(), true);
  removePort();
  assert.equal(leaving(), false);
  proxyChanged = true;
  removeProxy();
  assert.equal(leaving(), false);
});
