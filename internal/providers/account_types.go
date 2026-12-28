package providers

import "time"

// QueryConfig 定义默认或独立查询连接；秘密字段读取只返回 ***，保存空串或 *** 均保留原值。
type QueryConfig struct {
	// Mode 接入方式：sub2api 或 custom；空表示未配置。自定义 API 仅用于查询余额。
	Mode string `json:"mode"`
	// BaseURL 内置站点地址；空时保存供应商地址。
	BaseURL string `json:"baseUrl"`
	// RefreshToken 为 Sub2API 续期凭据，读取只返回掩码。
	RefreshToken string `json:"refreshToken"`
	// AccessToken、APIKey 为已移除旧接入方式遗留字段，仅作结构兼容保留。
	AccessToken string `json:"accessToken"`
	APIKey      string `json:"apiKey"`
	// UserID 为已移除旧接入方式遗留字段。
	UserID string `json:"userId"`
	// QuotaDivisor 为已移除旧接入方式遗留字段。
	QuotaDivisor float64 `json:"quotaDivisor"`
	// Method、URL 是自定义 GET/POST 请求；URL 查询参数读取时逐值掩码，留空/掩码保留。
	Method string `json:"method"`
	URL    string `json:"url"`
	// Headers、Body 是加密保存的请求头 JSON 与 POST JSON；读取只返回掩码。
	Headers string `json:"headers"`
	Body    string `json:"body"`
	// BalancePath 是自定义余额点路径，Currency 为原币种，默认 USD。
	BalancePath string `json:"balancePath"`
	Currency    string `json:"currency"`
}

// QueryStatus 保存单个字段最近查询状态及最后成功时间；失败不清除旧值。
type QueryStatus struct {
	// State 为 unknown、success 或 failed；Error 为不含凭据的失败原因。
	State string `json:"state"`
	Error string `json:"error"`
	// LastSuccess 为最后成功时间，零值表示从未成功。
	LastSuccess time.Time `json:"lastSuccess"`
}

// AccountBalance 保留原币种金额及独立上游额度；nil 表示未知，0 有效。
type AccountBalance struct {
	// Amount、Cash、Points、Used 分别为余额、现金、积分、上游已用。
	Amount *float64 `json:"amount"`
	Cash   *float64 `json:"cash"`
	Points *float64 `json:"points"`
	Used   *float64 `json:"used"`
	// Currency 原币种；Subscription 为不包含认证的上游订阅对象 JSON。
	Currency     string `json:"currency"`
	Subscription string `json:"subscription"`
	// Status、SubscriptionStatus、Checkin 分别记录余额、订阅与签到结果。
	Status             QueryStatus `json:"status"`
	SubscriptionStatus QueryStatus `json:"subscriptionStatus"`
	Checkin            QueryStatus `json:"checkin"`
}

// ProviderAccount 是默认查询连接与已保存的余额结果，不包含任何明文凭据。
type ProviderAccount struct {
	// ProviderID 为所属供应商，Config 为脱敏连接。
	ProviderID string      `json:"providerId"`
	Config     QueryConfig `json:"config"`
	// MonthlyQuota、Checkin 为旧兼容字段，界面不编辑。
	MonthlyQuota float64 `json:"monthlyQuota"`
	Checkin      bool    `json:"checkin"`
	// Balance 为最近结果，失败保留旧值。
	Balance AccountBalance `json:"balance"`
}

// ProviderAccountDraft 只允许修改账户连接配置，不接收客户端余额结果。
type ProviderAccountDraft struct {
	// Config、MonthlyQuota、Checkin 与 ProviderAccount 同名字段含义一致。
	Config       QueryConfig `json:"config"`
	MonthlyQuota float64     `json:"monthlyQuota"`
	Checkin      bool        `json:"checkin"`
	// ValidationID 仅为旧客户端兼容保留；保存不再采用临时验证余额。
	ValidationID string `json:"validationId"`
}

// ProviderKeyQuery 保存每把 Key 的连接选择、独立来源和同步状态。
type ProviderKeyQuery struct {
	// KeyID 为本地 Key；ReuseProvider 默认 true 表示跟随供应商默认连接，false 使用独立 Sub2API Config。
	KeyID         string      `json:"keyId"`
	ReuseProvider bool        `json:"reuseProvider"`
	Config        QueryConfig `json:"config"`
	// NameSource 为 manual、upstream_key、upstream_group；MultiplierSource 为 manual、upstream。
	NameSource       string `json:"nameSource"`
	MultiplierSource string `json:"multiplierSource"`
	// 以下路径字段仅为旧 JSON 文档兼容保留，现行规则不使用自定义 Key 路径。
	NamePath       string `json:"namePath,omitempty"`
	GroupPath      string `json:"groupPath,omitempty"`
	MultiplierPath string `json:"multiplierPath,omitempty"`
	KeyPath        string `json:"keyPath,omitempty"`
	// GroupName 为只读上游分组，NameStatus 与 MultiplierStatus 独立记录字段状态。
	GroupName        string      `json:"groupName"`
	NameStatus       QueryStatus `json:"nameStatus"`
	MultiplierStatus QueryStatus `json:"multiplierStatus"`
}

// ProviderKeyQueryDraft 为可保存的 Key 查询配置，不允许伪造同步结果。
type ProviderKeyQueryDraft struct {
	// ReuseProvider 表示跟随供应商默认连接；false 时 Config 必须为 Sub2API。
	ReuseProvider bool        `json:"reuseProvider"`
	Config        QueryConfig `json:"config"`
	// NameSource、MultiplierSource 分别指定名称和倍率来源。
	NameSource       string `json:"nameSource"`
	MultiplierSource string `json:"multiplierSource"`
}

// ProviderAccountRefresh 汇总同步完成后的本地状态。
type ProviderAccountRefresh struct {
	// Accounts 与 Keys 仅包含本次指定范围的本地最新状态。
	Accounts []ProviderAccount  `json:"accounts"`
	Keys     []ProviderKeyQuery `json:"keys"`
	// Failures 汇总本次主动查询中的失败项，单项失败不影响其他项完成。
	Failures []ProviderSyncFailure `json:"failures"`
}

// ProviderSyncFailure 描述一次主动同步中某项失败，不包含凭据。
type ProviderSyncFailure struct {
	// ProviderID 与 KeyID 定位失败对象；KeyID 为空表示供应商余额。
	ProviderID string `json:"providerId"`
	KeyID      string `json:"keyId,omitempty"`
	Label      string `json:"label"`
	Error      string `json:"error"`
}

// ProviderSyncReport 汇总一轮同步的成功与失败统计。
type ProviderSyncReport struct {
	// Updated 为本次成功写入的字段项数（余额、名称、倍率分别计数）。
	Updated int `json:"updated"`
	// Failures 为本次主动同步产生的失败明细；后台静默失败不在此列表产生前台提示。
	Failures []ProviderSyncFailure `json:"failures"`
}

// ProviderRefreshNotice 在后台同步完成后广播，通知页面批量重读本地快照。
type ProviderRefreshNotice struct {
	// Manual 表示本轮由用户主动操作触发（非静默定时/恢复任务），可展示汇总反馈。
	Manual bool `json:"manual"`
	// Report 汇总本轮同步结果。
	Report ProviderSyncReport `json:"report"`
}

// ProviderAccountValidation 只返回测试余额的临时结果；不写入正式余额。
type ProviderAccountValidation struct {
	// ID 为临时查询引用；只用于界面识别本轮结果，保存不采用该结果。
	ID string `json:"id"`
	// Balance 为本次草稿临时查询结果，不代表已写入正式账户。
	Balance AccountBalance `json:"balance"`
}
