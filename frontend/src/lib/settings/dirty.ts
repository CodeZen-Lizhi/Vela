/** 每个挂载的表单只登记读取函数，导航时读取当前值，不复制草稿或凭据。 */
const drafts = new Set<() => boolean>();

/** 在表单挂载时登记，返回供 Svelte 销毁时调用的注销函数。 */
export function registerDraft(changed: () => boolean): () => void {
  drafts.add(changed);
  return () => { drafts.delete(changed); };
}

/** 仅离开设置主页面时确认，分类切换和无草稿导航直接放行。 */
export function needsDiscardConfirmation(current: string, target: string): boolean {
  return current === "设置" && target !== "设置" && [...drafts].some(changed => changed());
}
