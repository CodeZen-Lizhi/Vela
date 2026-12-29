import type {
  VerificationLine,
  VerificationReport,
  VerificationTarget,
} from "$lib/generated/mygo";

/** 三类结论的展示文案；未知值保留不可判断语义。 */
export const conclusions: Record<string, string> = {
  match: "与预期接近",
  difference: "存在差异",
  insufficient: "证据不足 / 无法判断",
};
/** 请求协议为显式选择，空值不作为默认协议。 */
export const protocols = [
  { value: "chat_completions", label: "OpenAI Chat Completions" },
  { value: "responses", label: "OpenAI Responses" },
  { value: "messages", label: "Anthropic Messages" },
  { value: "gemini", label: "Gemini 原生协议" },
];
/** 思考强度业务值及中文名称。 */
export const efforts = [
  { value: "auto", label: "自动" },
  { value: "low", label: "低" },
  { value: "medium", label: "中" },
  { value: "high", label: "高" },
];
/** 显示真实毫秒时间；未执行使用独立占位。 */
export function time(value: number): string {
  return value
    ? new Date(value).toLocaleString("zh-CN", { hour12: false })
    : "未执行";
}
/** 置信度仅呈现上游实际返回值，不将缺失转换为零。 */
export function probability(value: number | null | undefined): string {
  return value == null ? "未知" : `${(value * 100).toFixed(1)}%`;
}
/** 将思考强度转换为中文，保留未知值便于诊断。 */
export function effort(value: string): string {
  return efforts.find((item) => item.value === value)?.label ?? value;
}
/** 精确比较执行线路与参考选择，避免新选择沿用旧报告覆盖；旧报告缺失选择视为空。 */
export function sameLine(
  left: VerificationLine,
  right: VerificationLine,
): boolean {
  return (
    left.modelId === right.modelId &&
    left.keyId === right.keyId &&
    left.protocol === right.protocol &&
    left.effort === right.effort &&
    (left.referenceModel ?? "") === (right.referenceModel ?? "")
  );
}
/** 复测必须仍能找到相同出站模型和地址，不把旧报告静默替换为新目标。 */
export function unavailable(
  report: VerificationReport,
  targets: VerificationTarget[],
): string {
  const current = targets.find(
    (target) =>
      target.providerId === report.target.providerId &&
      target.modelId === report.target.modelId &&
      target.keyId === report.target.keyId,
  );
  if (!current) return "目标已删除或不再兼容";
  return (
    current.reason ||
    (current.requestModel !== report.target.requestModel ||
    current.url !== report.target.url
      ? "实际请求模型或地址已变化，请从计划执行"
      : "")
  );
}

/** 按已核实的上游诊断提供中文解释，未知诊断原样保留。 */
export function diagnosis(reason: string): string {
  if (reason === "Upstream timeout" || reason === "context deadline exceeded")
    return "等待上游响应超时。";
  if (reason === "Scoring failed. Check that the reference bank and detector files are valid.")
    return "评分失败，请检查参考库与检测器文件是否有效。";
  if (reason === "Each input round must contain one to three outputs with text and a positive integer expected_count.")
    return "每轮需提供 1 至 3 条含文本的回答，预期数字个数须为正整数。";
  if (
    reason ===
    "Confidence is a closed-set probability within the reference bank."
  )
    return "置信度表示当前参考库候选集合内的相对可能性，不能视为模型身份真实性概率。";
  if (
    reason ===
    "The confidence calibration does not match this detector. Confidence is unavailable."
  )
    return "置信度校准数据与当前检测器不匹配，无法提供有效置信度。";
  if (
    reason ===
    "Consecutive numbers change differently from the language-model replies in the reference bank. Program-generated, sorted or shuffled numbers often do this. No ranking was produced."
  )
    return "回答中的相邻数字变化模式与参考库中的模型回答不同，可能呈现程序生成、排序或打乱数字的特征，本轮未生成排名。";
  const partial = reason.match(
    /^Ranked (\d+) valid samples?\. Confidence requires three valid samples\.$/,
  );
  if (partial)
    return `已根据 ${partial[1]} 条有效样本生成候选排名；计算置信度需要完整的 3 条有效样本。`;
  const insufficient = reason.match(
    /^Received (\d+)\/3 valid samples\. Three valid samples are required\.$/,
  );
  if (insufficient)
    return `本轮仅收到 ${insufficient[1]} / 3 条有效样本，未满足评分所需的 3 条有效样本。`;
  const numbers = reason.match(/^Too few valid numbers: (\d+); need at least (\d+)\.$/);
  if (numbers) return `仅收到 ${numbers[1]} 个有效数字，至少需要 ${numbers[2]} 个。`;
  return reason || "未提供额外诊断说明";
}
