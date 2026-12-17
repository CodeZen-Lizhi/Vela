package privacy

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// comparisonContextEdge 限制单段普通上下文保留在命中附近的字节数。
	comparisonContextEdge = 900
	// comparisonItemLimit 限制单条对照序列化前的有效内容大小。
	comparisonItemLimit = 16 << 10
	// comparisonSetLimit 限制单笔请求全部正文对照的大小，避免正文快照之外无界增长。
	comparisonSetLimit = 256 << 10
	// comparisonItemCap 限制单笔请求保留的对照条数。
	comparisonItemCap = 200
)

// captureEntry 保存一次扫描中替换片段的原始位置和有序对照片段。
type captureEntry struct {
	path  []string
	parts []ComparisonPart
}

// Comparisons 返回本轮请求正文的安全对照快照；原值仍只存在于会话映射中。
func (t *Turn) Comparisons() *ComparisonSet {
	if t == nil || t.comparison == nil || len(t.comparison.Items) == 0 {
		return nil
	}
	result := &ComparisonSet{
		Items:     make([]Comparison, 0, len(t.comparison.Items)),
		Truncated: t.comparison.Truncated,
	}
	for _, item := range t.comparison.Items {
		next := item
		next.Parts = append([]ComparisonPart(nil), item.Parts...)
		result.Items = append(result.Items, next)
	}
	return result
}

// appendPath 复制路径后追加一段，避免递归分支共享并覆盖父路径。
func appendPath(path []string, segment string) []string {
	next := make([]string, len(path)+1)
	copy(next, path)
	next[len(path)] = segment
	return next
}

// buildComparisons 将扫描捕获转换为有界的用户可读消息；不把敏感原值写入结果。
func buildComparisons(root map[string]any, entries []captureEntry) *ComparisonSet {
	result := &ComparisonSet{Items: make([]Comparison, 0, min(len(entries), comparisonItemCap))}
	used := 0
	for _, entry := range entries {
		if len(entry.parts) == 0 {
			continue
		}
		if len(result.Items) >= comparisonItemCap {
			result.Truncated = true
			break
		}
		doc, path := captureLocation(root, entry.path)
		role, label, field := describeCapture(doc, path)
		parts, cut := fitComparisonParts(entry.parts, comparisonItemLimit)
		if len(parts) == 0 {
			result.Truncated = true
			continue
		}
		cost := comparisonPartsCost(parts)
		if used+cost > comparisonSetLimit {
			result.Truncated = true
			break
		}
		used += cost
		result.Items = append(result.Items, Comparison{Role: role, Label: label, Field: field, Parts: parts})
		if cut {
			result.Truncated = true
		}
	}
	if len(result.Items) == 0 {
		return nil
	}
	return result
}

// captureLocation 去掉 Gemini 批量包装层，让对照位置仍指向真实内容容器。
func captureLocation(root map[string]any, path []string) (map[string]any, []string) {
	if len(path) > 0 && path[0] == "generateContentRequest" {
		if wrapped, ok := root["generateContentRequest"].(map[string]any); ok {
			return wrapped, path[1:]
		}
	}
	return root, path
}

// fitComparisonParts 在保留命中片段的前提下裁剪过长上下文，并报告是否发生截断。
func fitComparisonParts(parts []ComparisonPart, limit int) ([]ComparisonPart, bool) {
	out := make([]ComparisonPart, 0, len(parts))
	used := 0
	truncated := false
	for _, part := range parts {
		if part.Kind == "" {
			if part.Text == "" {
				continue
			}
			text, cut := clipContext(part.Text, comparisonContextEdge)
			cost := len(text) + len(`{"text":""},`)
			if used+cost > limit {
				truncated = true
				break
			}
			out = append(out, ComparisonPart{Text: text})
			used += cost
			if cut {
				truncated = true
			}
			continue
		}
		cost := comparisonPartCost(part)
		if used+cost > limit {
			truncated = true
			break
		}
		out = append(out, part)
		used += cost
	}
	return out, truncated
}

// comparisonPartsCost 估算序列化成本，避免持久化异常大的对照快照。
func comparisonPartsCost(parts []ComparisonPart) int {
	total := 0
	for _, part := range parts {
		if part.Kind == "" {
			total += len(part.Text) + len(`{"text":""},`)
		} else {
			total += comparisonPartCost(part)
		}
	}
	return total
}

// comparisonPartCost 为替换片段保留固定字段和 JSON 标点余量。
func comparisonPartCost(part ComparisonPart) int {
	return len(part.Kind) + len(part.Masked) + len(part.Alias) + 24
}

// clipContext 保留超长普通文本的首尾片段，同时保持 UTF-8 字符边界。
func clipContext(text string, edge int) (string, bool) {
	if len(text) <= 2*edge {
		return text, false
	}
	return clipRunePrefix(text, edge) + "\n…\n" + clipRuneSuffix(text, edge), true
}

// clipRunePrefix 截取不超过字节预算的完整 UTF-8 前缀。
func clipRunePrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// clipRuneSuffix 截取不超过字节预算的完整 UTF-8 后缀。
func clipRuneSuffix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	start := len(text) - limit
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

// describeCapture 根据协议结构和 JSON 路径生成消息角色与字段名称，不输出具体路径。
func describeCapture(doc map[string]any, path []string) (role, label, field string) {
	if len(path) == 0 {
		return "field", "请求正文", "正文"
	}
	switch path[0] {
	case "messages":
		return describeItemList(doc["messages"], path, "user")
	case "input":
		return describeInput(doc["input"], path)
	case "contents":
		return describeItemList(doc["contents"], path, "user")
	case "system", "system_instruction", "systemInstruction":
		return "system", "系统提示", describeField(path[1:])
	case "instructions":
		return "system", "系统指令", describeField(path[1:])
	case "tools", "functions":
		return "toolDefinition", "工具定义", describeField(path[1:])
	default:
		return "field", "请求文本", describeField(path)
	}
}

// describeItemList 为消息数组按角色编号，用于区分同一会话中的多条同类消息。
func describeItemList(value any, path []string, fallbackRole string) (role, label, field string) {
	items, _ := value.([]any)
	if len(path) >= 2 {
		if index, ok := pathIndex(path[1]); ok && index < len(items) {
			item, _ := items[index].(map[string]any)
			role = normalizedRole(textValue(item["role"]), fallbackRole)
			ordinal := sameTitleOrdinal(items, index, func(raw any) string {
				entry, _ := raw.(map[string]any)
				return roleTitle(normalizedRole(textValue(entry["role"]), fallbackRole))
			})
			return role, roleTitle(role) + " " + strconv.Itoa(ordinal), describeField(path[2:])
		}
	}
	return normalizedRole(fallbackRole, "user"), roleTitle(normalizedRole(fallbackRole, "user")) + " 1", describeField(path[1:])
}

// describeInput 识别 Responses 的字符串输入、消息条目与函数调用条目。
func describeInput(value any, path []string) (role, label, field string) {
	if len(path) == 1 {
		if _, ok := value.(string); ok {
			return "user", "用户消息 1", "正文"
		}
		return "user", "输入内容", describeField(nil)
	}
	items, _ := value.([]any)
	index, ok := pathIndex(path[1])
	if !ok || index >= len(items) {
		return "user", "输入内容", describeField(path[1:])
	}
	item, _ := items[index].(map[string]any)
	kind := textValue(item["type"])
	switch kind {
	case "function_call", "custom_tool_call":
		ordinal := sameTitleOrdinal(items, index, func(raw any) string {
			entry, _ := raw.(map[string]any)
			if name := textValue(entry["type"]); name == "function_call" || name == "custom_tool_call" {
				return "工具调用"
			}
			return ""
		})
		return "assistant", "工具调用 " + strconv.Itoa(ordinal), describeField(path[2:])
	case "function_call_output", "custom_tool_call_output":
		ordinal := sameTitleOrdinal(items, index, func(raw any) string {
			entry, _ := raw.(map[string]any)
			if name := textValue(entry["type"]); name == "function_call_output" || name == "custom_tool_call_output" {
				return "工具结果"
			}
			return ""
		})
		return "tool", "工具结果 " + strconv.Itoa(ordinal), describeField(path[2:])
	}
	fallback := "user"
	role = normalizedRole(textValue(item["role"]), fallback)
	ordinal := sameTitleOrdinal(items, index, func(raw any) string {
		entry, _ := raw.(map[string]any)
		if name := textValue(entry["type"]); strings.HasSuffix(name, "_call") || strings.HasSuffix(name, "_call_output") {
			return ""
		}
		return roleTitle(normalizedRole(textValue(entry["role"]), fallback))
	})
	return role, roleTitle(role) + " " + strconv.Itoa(ordinal), describeField(path[2:])
}

// normalizedRole 归一协议角色，模型角色统一归入助手以便显示。
func normalizedRole(raw, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "model":
		return "assistant"
	case "function":
		return "tool"
	case "system", "developer", "user", "assistant", "tool":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return fallback
	}
}

// roleTitle 返回角色对应的用户可读名称。
func roleTitle(role string) string {
	switch role {
	case "system":
		return "系统消息"
	case "developer":
		return "开发者消息"
	case "user":
		return "用户消息"
	case "assistant":
		return "助手消息"
	case "tool":
		return "工具消息"
	default:
		return "消息"
	}
}

// sameTitleOrdinal 统计当前位置在同标题条目中的顺序，从 1 开始。
func sameTitleOrdinal(items []any, index int, title func(any) string) int {
	current := title(items[index])
	count := 0
	for position := 0; position <= index && position < len(items); position++ {
		if current != "" && title(items[position]) == current {
			count++
		}
	}
	return max(1, count)
}

// describeField 将路径末尾的业务字段映射为用户能读懂的中文字段名。
func describeField(path []string) string {
	if len(path) == 0 {
		return "正文"
	}
	has := func(segment string) bool {
		for _, item := range path {
			if item == segment {
				return true
			}
		}
		return false
	}
	if has("arguments") || has("functionCall") || has("function_call") || has("input") && (has("content") || has("parts")) {
		return "工具调用参数"
	}
	if has("tool_result") || has("functionResponse") {
		return "工具结果"
	}
	tail := path
	for len(tail) > 0 {
		if _, ok := pathIndex(tail[len(tail)-1]); !ok && tail[len(tail)-1] != "$json" {
			break
		}
		tail = tail[:len(tail)-1]
	}
	if len(tail) == 0 {
		return "正文"
	}
	switch tail[len(tail)-1] {
	case "text", "content":
		return "正文"
	case "query":
		return "检索内容"
	case "description":
		return "说明"
	case "name":
		return "名称"
	case "output":
		return "输出内容"
	case "input":
		return "输入内容"
	case "prompt":
		return "提示词"
	case "instructions":
		return "系统指令"
	case "system":
		return "系统提示"
	default:
		return "其他文本"
	}
}

// pathIndex 解析非负数组下标，拒绝负数和非法文本。
func pathIndex(segment string) (int, bool) {
	index, err := strconv.Atoi(segment)
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

// textValue 仅读取 JSON 字符串，缺失或其他类型按空处理。
func textValue(value any) string {
	text, _ := value.(string)
	return text
}
