import anthropicLogo from "$lib/assets/providers/anthropic.svg";
import openaiLogo from "$lib/assets/providers/openai.svg";
import googleLogo from "$lib/assets/providers/google.svg";
import xaiLogo from "$lib/assets/providers/xai.svg";
import metaLogo from "$lib/assets/providers/meta.svg";
import mistralLogo from "$lib/assets/providers/mistral.svg";
import deepseekLogo from "$lib/assets/providers/deepseek.svg";
import alibabaLogo from "$lib/assets/providers/alibaba.svg";
import moonshotLogo from "$lib/assets/providers/moonshotai.svg";
import zhipuLogo from "$lib/assets/providers/zhipuai.svg";
import minimaxLogo from "$lib/assets/providers/minimax.svg";
import volcengineLogo from "$lib/assets/providers/volcengine.svg";
import tencentLogo from "$lib/assets/providers/tencent-tokenhub.svg";
import stepfunLogo from "$lib/assets/providers/stepfun.svg";
import xiaomiLogo from "$lib/assets/providers/xiaomi.svg";

/**
 * 厂商条只列热门官方厂商，顺序即展示顺序：id 为 basellm 供应商标识，label 为界面名称，logo 为本地品牌图标。
 * 未列出的来源不在厂商条出现，仍可通过搜索选到。
 */
export const brands = [
  { id: "anthropic", label: "Anthropic", logo: anthropicLogo },
  { id: "openai", label: "OpenAI", logo: openaiLogo },
  { id: "google", label: "Google", logo: googleLogo },
  { id: "xai", label: "xAI", logo: xaiLogo },
  { id: "meta", label: "Meta", logo: metaLogo },
  { id: "mistral", label: "Mistral", logo: mistralLogo },
  { id: "deepseek", label: "DeepSeek", logo: deepseekLogo },
  { id: "alibaba", label: "阿里通义", logo: alibabaLogo },
  { id: "moonshotai", label: "月之暗面", logo: moonshotLogo },
  { id: "zhipuai", label: "智谱", logo: zhipuLogo },
  { id: "minimax", label: "MiniMax", logo: minimaxLogo },
  { id: "volcengine", label: "火山方舟", logo: volcengineLogo },
  { id: "tencent-tokenhub", label: "腾讯混元", logo: tencentLogo },
  { id: "stepfun", label: "阶跃星辰", logo: stepfunLogo },
  { id: "xiaomi", label: "小米", logo: xiaomiLogo },
];
