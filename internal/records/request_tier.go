package records

import (
	"net/http"
	"strings"
)

// requestTier 优先保留正文中的明确档位；OpenAI 请求缺失时从 Codex 路由提示头补充，不根据响应推断客户端选择。
func requestTier(value any, headers http.Header, protocol string) string {
	if tier, ok := value.(string); ok && tier != "" {
		return tier
	}
	switch strings.TrimPrefix(protocol, "openai:") {
	case "responses", "chat":
	default:
		return ""
	}
	// 握手头可能跨多个 WebSocket 轮次复用，正文中的 default 必须能覆盖旧的 priority 提示。
	var tier string
	for _, hint := range headers.Values("X-Codex-Routing-Hint") {
		for _, parameter := range strings.Split(hint, ";") {
			name, value, found := strings.Cut(strings.TrimSpace(parameter), "=")
			if !found || name != "tier" {
				continue
			}
			value = strings.TrimSpace(value)
			switch value {
			case "fast", "priority", "ultrafast", "flex", "default", "auto", "standard":
			default:
				return ""
			}
			if tier != "" && tier != value {
				return ""
			}
			tier = value
		}
	}
	return tier
}
