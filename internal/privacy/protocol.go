package privacy

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

// decodeDocument 保留工具参数中的大整数和金额精度。
func decodeDocument(body []byte, out any) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	return decoder.Decode(out) == nil && len(bytes.TrimSpace(body[decoder.InputOffset():])) == 0
}

// Request 处理四种原生对话、压缩和计数请求，未命中时复用原始载荷。
func (t *Turn) Request(body []byte) ([]byte, error) {
	var doc map[string]any
	if !decodeDocument(body, &doc) || doc == nil {
		return nil, errors.New("脱敏请求必须是 JSON 对象")
	}
	before := len(t.aliases)
	if !t.maskDocument(doc, ordinary) {
		return body, nil
	}
	// 后面的配置块可能首次标明前面消息引用的是密码。只在新增映射时补查较早文本。
	if len(t.aliases) > before {
		t.maskDocument(doc, ordinary)
	}
	return json.Marshal(doc)
}

// fieldMode 区分协议、工具业务值及客户端声明。
type fieldMode int

const (
	// ordinary 是对话协议，toolValue 是工具的自由结构，definition 只扫描描述。
	ordinary fieldMode = iota
	toolValue
	definition
)

// opaqueBlock 识别必须按供应商原样回传的签名、思考与媒体块。
func opaqueBlock(m map[string]any) bool {
	if m["thought"] == true || m["thoughtSignature"] != nil || m["thought_signature"] != nil {
		return true
	}
	switch m["type"] {
	case "thinking", "thinking_delta", "redacted_thinking", "signature_delta", "input_image", "image", "input_audio", "audio", "input_file", "document", "base64":
		return true
	}
	return false
}

// maskDocument 仅在工具载荷内允许同名协议字段成为可替换的业务值。
func (t *Turn) maskDocument(v any, mode fieldMode) bool {
	changed := false
	switch m := v.(type) {
	case []any:
		for i, item := range m {
			if s, ok := item.(string); ok && mode != definition {
				masked := t.Mask(s)
				if s != masked {
					m[i] = masked
					changed = true
				}
			} else if t.maskDocument(item, mode) {
				changed = true
			}
		}
	case map[string]any:
		if mode == ordinary && opaqueBlock(m) {
			return false
		}
		// 固定遍历顺序，让同一请求中的已知值匹配不受 map 迭代次序影响。
		for _, key := range slices.Sorted(maps.Keys(m)) {
			item := m[key]
			next := mode
			if mode == ordinary {
				switch key {
				case "signature", "thoughtSignature", "thought_signature", "encrypted_content", "encrypted_index", "reasoning_opaque", "model", "id", "type", "role", "name", "namespace", "server_label", "server_name", "prompt_cache_key", "image_url", "file_data", "inlineData", "inline_data", "fileData", "file_id", "media_type", "mimeType", "cache_control", "status", "stop_reason", "finish_reason":
					continue
				case "tools", "functions", "tool_choice", "toolConfig", "tool_config", "response_format", "output_config", "generationConfig", "generation_config", "stream_options":
					next = definition
				case "text":
					if _, ok := item.(map[string]any); ok {
						next = definition
					}
				case "args", "arguments", "action", "response":
					next = toolValue
				case "input":
					if m["type"] != "response.create" && m["type"] != nil {
						next = toolValue
					}
				case "output":
					if m["type"] == "function_call_output" || m["type"] == "custom_tool_call_output" {
						next = toolValue
					}
				default:
					if strings.HasSuffix(key, "_id") || strings.HasSuffix(key, "Id") {
						continue
					}
				}
			}
			s, ok := item.(string)
			if !ok {
				if t.maskDocument(item, next) {
					changed = true
				}
				continue
			}
			if next == definition && key != "description" || strings.HasPrefix(s, "data:") && strings.Contains(s, ";base64,") {
				continue
			}
			masked := t.maskString(key, s, mode)
			if masked != s {
				m[key] = masked
				changed = true
			}
		}
	}
	return changed
}

// maskString 对字符串包裹的 JSON 参数先解码再脱敏，避免破坏反斜杠和引号。
func (t *Turn) maskString(key, s string, mode fieldMode) string {
	if mode == ordinary && (key == "arguments" || key == "output" || key == "content" || key == "input") {
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var nested any
			if decodeDocument([]byte(trimmed), &nested) {
				if !t.maskDocument(nested, toolValue) {
					return s
				}
				// nested 只含已解析过的 JSON 标量、容器及替换后的字符串。
				encoded, _ := json.Marshal(nested)
				return string(encoded)
			}
		}
	}
	return t.MaskField(key, s)
}
