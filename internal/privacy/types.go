// Package privacy 在本机处理网关对话文本，不持久化反向映射。
package privacy

// Config 保存全局隐私策略和用户自定义规则。
type Config struct {
	// Enabled 控制新请求是否执行保护。
	Enabled bool `json:"enabled"`
	// ToolRestore 按代号类型指定工具还原策略，空表表示全部保留代号。
	ToolRestore map[string]string `json:"toolRestore"`
	// RestoreTools 兼容旧配置，仅在缺少逐项策略时生效。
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

// Comparison 表示请求正文中一段发生替换的文本对照，不保存未遮蔽原值。
type Comparison struct {
	// Role、Label、Field 分别标识消息角色、可读消息顺序和该段所属字段。
	Role  string `json:"role"`
	Label string `json:"label"`
	Field string `json:"field"`
	// Parts 按前后顺序保存普通上下文、星号遮蔽片段和实际发送代号。
	Parts []ComparisonPart `json:"parts"`
}

// ComparisonPart 是消息对照中的一个片段，普通文本与替换片段二选一。
type ComparisonPart struct {
	// Text 是未命中的普通上下文；Kind、Masked、Alias 只用于发生替换的位置。
	Text   string `json:"text,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Masked string `json:"masked,omitempty"`
	Alias  string `json:"alias,omitempty"`
}

// ComparisonSet 是一笔逻辑请求的正文对照快照；原值仍只存在于会话映射中。
type ComparisonSet struct {
	// Items 按正文出现顺序保存发生替换的字段；Truncated 表示超过大小或条数上限。
	Items     []Comparison `json:"items"`
	Truncated bool         `json:"truncated,omitempty"`
}
