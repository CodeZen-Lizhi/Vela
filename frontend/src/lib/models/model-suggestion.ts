/** 只匹配已知系列，未知模型不推断厂商、能力或价格。 */
const series: Record<string, [string, string]> = {
  gpt: ["GPT", "openai"], claude: ["Claude", "anthropic"],
  gemini: ["Gemini", "google"], deepseek: ["DeepSeek", "deepseek"],
  qwen: ["Qwen", "alibaba"], grok: ["Grok", "xai"],
  llama: ["Llama", "meta"], mistral: ["Mistral", "mistral"],
  kimi: ["Kimi", "moonshotai"], glm: ["GLM", "zhipuai"],
  minimax: ["MiniMax", "minimax"], doubao: ["Doubao", "volcengine"],
  hunyuan: ["Hunyuan", "tencent-tokenhub"], step: ["Step", "stepfun"],
  mimo: ["MiMo", "xiaomi"],
};

/** 保留模型 ID，按最后一段生成可编辑的显示名和品牌建议。 */
export function suggestModel(id: string) {
  const words = (id.trim().split("/").at(-1) ?? "").split(/[-_\s]+/).filter(Boolean);
  const known = series[words[0]?.toLowerCase() ?? ""];
  const name = words.map((word, i) => {
    if (i === 0 && Array.isArray(known)) return known[0];
    return word.charAt(0).toUpperCase() + word.slice(1);
  }).join(" ");
  return { name: name.slice(0, 80), brandId: Array.isArray(known) ? known[1] : "" };
}
