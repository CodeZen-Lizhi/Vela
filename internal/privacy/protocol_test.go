package privacy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// protocolTurn 用真实引擎产生含 JSON 转义符的映射。
func protocolTurn(t *testing.T, tools bool) *Turn {
	t.Helper()
	e, err := NewEngine(Config{Enabled: true, Secrets: true, Words: []string{"Nocturne", `x"Blue\bird`}, RestoreTools: tools}, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return e.Begin("dialog")
}

// TestProtocolMask 保护签名、工具声明和媒体，检查嵌套参数与计数请求。
func TestProtocolMask(t *testing.T) {
	turn := protocolTurn(t, false)
	for _, raw := range []string{
		`{"messages":[{"content":"Nocturne","tool_calls":[{"function":{"arguments":"{\"password\":\"a8b9c0d1Ab\"}"}}]}]}`,
		`{"input":[{"type":"function_call_output","output":"Nocturne"}]}`,
		`{"messages":[{"content":[{"type":"tool_use","input":{"name":"Nocturne"}}]}]}`,
		`{"generateContentRequest":{"contents":[{"parts":[{"functionResponse":{"response":{"data":"Nocturne","n":9007199254740993}}}]}]}}`,
	} {
		masked, err := turn.Request([]byte(raw))
		if err != nil || !json.Valid(masked) || bytes.Contains(masked, []byte("Nocturne")) || bytes.Contains(masked, []byte("a8b9c0d1Ab")) || !bytes.Contains(masked, []byte("{{")) {
			t.Fatalf("%s %v", masked, err)
		}
		if strings.Contains(raw, "9007199254740993") && !bytes.Contains(masked, []byte("9007199254740993")) {
			t.Fatal("大整数变化")
		}
	}
	kept := `{"model":"Nocturne","tools":[{"name":"Nocturne","parameters":{"enum":["Nocturne"]}}],"input":[{"type":"thinking","thinking":"Nocturne","signature":"Nocturne"},{"type":"input_image","image_url":"Nocturne"}],"encrypted_content":"Nocturne"}`
	if got, err := turn.Request([]byte(kept)); err != nil || string(got) != kept {
		t.Fatal(string(got), err)
	}
}

// TestProtocolRestore 验证同步回复和工具开关互不影响。
func TestProtocolRestore(t *testing.T) {
	for _, tools := range []bool{false, true} {
		turn := protocolTurn(t, tools)
		p := turn.Mask("Nocturne")
		var out bytes.Buffer
		w := turn.Writer(&out, false)
		if _, err := fmt.Fprintf(w, `{"content":[{"text":%q},{"type":"tool_use","input":{"name":%q}},{"type":"thinking","thinking":%q}]}`, p, p, p); err != nil {
			t.Fatal(err)
		}
		if err := w.Finish(); err != nil {
			t.Fatal(err)
		}
		if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"text":"Nocturne"`) || strings.Contains(out.String(), `"name":"Nocturne"`) != tools || strings.Contains(out.String(), `"thinking":"Nocturne"`) {
			t.Fatal(out.String())
		}
	}
}

// TestProtocolInterleaved 按单字节传输两条交错的工具调用，覆盖占位符所有分片边界和心跳。
func TestProtocolInterleaved(t *testing.T) {
	turn := protocolTurn(t, true)
	const original = `x"Blue\bird`
	p := turn.Mask(original)
	if !aliasRE.MatchString(p) {
		t.Fatal(p)
	}
	var out bytes.Buffer
	w := turn.Writer(&out, true)
	event := func(index int, delta string) {
		data := fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":%d,\"function\":{\"arguments\":%q}}]}}]}\n\n", index, delta)
		for i := 0; i < len(data); i++ {
			if _, err := w.Write([]byte(data[i : i+1])); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < len(p); i++ {
		event(1, p[i:i+1])
		event(0, "正文")
	}
	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(original)
	twice, _ := json.Marshal(string(b[1 : len(b)-1]))
	if !bytes.Contains(out.Bytes(), twice) || strings.Count(out.String(), "正文") != len(p) || strings.Contains(out.String(), "{{") {
		t.Fatal(out.String())
	}
}

// TestProtocolStreams 验证四类原生增量、心跳、未闭合模板和工具响应终态。
func TestProtocolStreams(t *testing.T) {
	for _, shape := range []string{
		`{"choices":[{"delta":{"content":%q}}]}`,
		`{"type":"response.output_text.delta","delta":%q}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":%q}}`,
		`{"candidates":[{"content":{"parts":[{"text":%q}]}}]}`,
		`{"type":"response.function_call_arguments.delta","delta":%q}`,
		`{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":%q}}`,
	} {
		turn := protocolTurn(t, true)
		alias := turn.Mask("Nocturne")
		for i := 1; i < len(alias); i++ {
			var out bytes.Buffer
			w := turn.Writer(&out, true)
			_, err := fmt.Fprintf(w, "data: "+shape+"\n\n: ping\n\ndata: "+shape+"\n\ndata: "+shape+"\n\n", alias[:i], alias[i:], "{{OPEN")
			if err != nil {
				t.Fatal(err)
			}
			if err = w.Finish(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "Nocturne") || !strings.Contains(out.String(), "{{OPEN") || !strings.Contains(out.String(), ": ping") {
				t.Fatal(out.String())
			}
		}
	}
}

// TestRequestComparisons 验证正文对照只保存角色、遮蔽前文和代号，可按当前会话还原原值。
func TestRequestComparisons(t *testing.T) {
	e := testRulesEngine(t, Config{Enabled: true, Secrets: true, Words: []string{"AcmePrivate"}})
	turn := e.Begin("dialog")
	raw := `{"messages":[{"role":"system","content":"规则 AcmePrivate"},{"role":"user","content":[{"type":"text","text":"请处理 AcmePrivate"}]},{"role":"assistant","tool_calls":[{"function":{"arguments":"{\"password\":\"secret-value-123\"}"}}]}]}`
	body, err := turn.Request([]byte(raw))
	if err != nil || !json.Valid(body) || bytes.Contains(body, []byte("AcmePrivate")) || bytes.Contains(body, []byte("secret-value-123")) {
		t.Fatal(string(body), err)
	}
	set := turn.Comparisons()
	if set == nil || len(set.Items) != 3 || set.Truncated {
		t.Fatalf("对照数量错误: %+v", set)
	}
	want := []struct{ role, label, field string }{
		{"system", "系统消息 1", "正文"},
		{"user", "用户消息 1", "正文"},
		{"assistant", "助手消息 1", "工具调用参数"},
	}
	for i, expected := range want {
		item := set.Items[i]
		if item.Role != expected.role || item.Label != expected.label || item.Field != expected.field {
			t.Fatalf("第 %d 条对照位置错误: %+v", i+1, item)
		}
	}
	stored, _ := json.Marshal(set)
	for _, secret := range []string{"AcmePrivate", "secret-value-123"} {
		if strings.Contains(string(stored), secret) {
			t.Fatalf("安全对照包含原值 %q: %s", secret, stored)
		}
	}
	rewritten := 0
	for _, item := range set.Items {
		for _, part := range item.Parts {
			if part.Kind == "" {
				continue
			}
			rewritten++
			if part.Masked != "***" || !aliasRE.MatchString(part.Alias) {
				t.Fatalf("替换片段格式错误: %+v", part)
			}
			if _, ok := e.Reveal(part.Alias); !ok {
				t.Fatalf("当前会话无法还原: %+v", part)
			}
		}
	}
	if rewritten != 3 {
		t.Fatalf("替换片段数: %d", rewritten)
	}
}

// TestEarlierMention 同轮较早消息中没有字段名的原值也需要保护。
func TestEarlierMention(t *testing.T) {
	turn := protocolTurn(t, false)
	body, err := turn.Request([]byte(`{"messages":[{"content":"使用 samplePass123 连接"},{"content":"DB_PASSWORD=samplePass123"}]}`))
	if err != nil || bytes.Contains(body, []byte("samplePass123")) || turn.Summary().Hits != 2 {
		t.Fatal(string(body), err, turn.Summary())
	}
}

// TestStreamPartialAliasSurvivesCrossLaneDrain 验证队列预算冲刷或其他内容块结束不会把半截代号泄露给客户端。
func TestStreamPartialAliasSurvivesCrossLaneDrain(t *testing.T) {
	for _, trigger := range []string{"content_block_stop", "queue_overflow"} {
		turn := protocolTurn(t, true)
		secret := "Nocturne"
		alias := turn.Mask(secret)
		var out bytes.Buffer
		w := turn.Writer(&out, true)
		half := alias[:len(alias)-8]
		rest := alias[len(alias)-8:]

		events := []string{
			fmt.Sprintf(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, half),
		}
		if trigger == "content_block_stop" {
			// 并行内容块 1 结束触发冲刷，lane 0 的半截代号仍在等待后半段。
			events = append(events, `{"type":"content_block_stop","index":1}`)
		} else {
			for i := 0; i < 130; i++ {
				events = append(events, `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"other lane"}}`)
			}
		}
		events = append(events,
			fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, rest),
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_stop"}`,
		)
		for _, ev := range events {
			if _, err := w.Write([]byte("data: " + ev + "\n\n")); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Finish(); err != nil {
			t.Fatal(err)
		}
		lane0 := strings.Builder{}
		for _, block := range strings.Split(strings.TrimSpace(out.String()), "\n\n") {
			for _, line := range strings.Split(block, "\n") {
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				var doc map[string]any
				if json.Unmarshal([]byte(strings.TrimSpace(line[5:])), &doc) != nil {
					continue
				}
				if idx, ok := doc["index"].(float64); ok && int(idx) == 0 {
					if delta, ok := doc["delta"].(map[string]any); ok {
						if txt, ok := delta["text"].(string); ok {
							lane0.WriteString(txt)
						}
					}
				}
			}
		}
		if lane0.String() != secret || strings.Contains(out.String(), half) {
			t.Fatalf("%s: lane0 应完整还原为原文且不外泄半截代号, got lane0=%q", trigger, lane0.String())
		}
	}
}
