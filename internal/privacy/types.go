// Package privacy 在本机处理网关对话文本，不持久化反向映射。
package privacy

// Config 保存全局隐私策略和用户自定义规则。
type Config struct {
	// Enabled 控制新请求是否执行保护。
	Enabled bool `json:"enabled"`
	// RestoreTools 允许向客户端工具参数写回原值。
	RestoreTools bool `json:"restoreTools"`
	// Secrets、Personal、Environment 分别启用凭据、个人及环境规则。
	Secrets     bool `json:"secrets"`
	Personal    bool `json:"personal"`
	Environment bool `json:"environment"`
	// IgnoreCase、WholeWord 控制词表的大小写与整词匹配。
	IgnoreCase bool `json:"ignoreCase"`
	WholeWord  bool `json:"wholeWord"`
	// Words、Allow 是自定义词和完整值白名单。
	Words []string `json:"words"`
	Allow []string `json:"allow"`
	// Actions 按类型覆盖默认动作，Rules 为自定义表达式。
	Actions map[string]string `json:"actions"`
	Rules   []Rule            `json:"rules"`
}

// Rule 定义用户表达式及其命中动作。
type Rule struct {
	// Name、Pattern、Action 分别为类型标识、表达式与处理方式。
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
	Action  string `json:"action"`
}

// PrivacySummary 是一轮逻辑请求的隐私统计，不包含原值。
type PrivacySummary struct {
	// Hits、Distinct、Unresolved 分别统计命中位置、不同值和未还原引用。
	Hits       int `json:"hits"`
	Distinct   int `json:"distinct"`
	Unresolved int `json:"unresolved"`
	// Blocked 标识规则拦截，Micros 为请求脱敏微秒数。
	Blocked bool  `json:"blocked"`
	Micros  int64 `json:"micros"`
	// Kinds 按类型统计命中位置。
	Kinds map[string]int `json:"kinds"`
}

// Summary 为引擎内部使用的统计类型别名。
type Summary = PrivacySummary
