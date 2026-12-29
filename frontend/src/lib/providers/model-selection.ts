import type { ProviderModelPermissions } from "$lib/generated/mygo";

/** 统一使用本地稳定身份勾选，名称和公开模型 ID 仅用于搜索及显示。 */
export interface SelectionModel {
  /** 本地稳定身份。 */
  id: string;
  /** 模型显示名称。 */
  name: string;
  /** 公开调用 ID。 */
  modelName: string;
  /** 与统一模型目录共用的类型。 */
  kind?: string;
  /** 关联变更提示，权限列表省略。 */
  status?: string;
}

/** 组合匹配名称或调用 ID 及模型类型，筛选不修改全局选择。 */
export function filterModels(models: SelectionModel[], query: string, kind: string) {
  const term = query.trim().toLowerCase();
  return models.filter((model) => (kind === "all" || model.kind === kind)
    && (model.name.toLowerCase().includes(term) || model.modelName.toLowerCase().includes(term)));
}

/** 仅增删给定身份，保留被筛选隐藏的勾选项。 */
export function updateSelection(selected: string[], checked: boolean, ids: string[]): string[] {
  const next = new Set(selected);
  for (const id of ids) {
    if (checked) next.add(id);
    else next.delete(id);
  }
  return [...next];
}

/** 指定模式下取消最后一个模型表示不提供任何模型，不能隐式扩大为全部权限。 */
export function updateSpecified(selected: string[], checked: boolean, ids: string[]): ProviderModelPermissions {
  return { allModels: false, modelIds: updateSelection(selected, checked, ids) };
}
