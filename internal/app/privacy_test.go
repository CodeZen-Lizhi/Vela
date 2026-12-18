package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/credentials"
	"github.com/CodeZen-Lizhi/vela/internal/privacy"
	"github.com/CodeZen-Lizhi/vela/internal/records"
	"github.com/coder/websocket"
)

// privacyFixture 使用隔离凭据和实际压缩归档，重载设置后启动网关。
func privacyFixture(t *testing.T) (*executionFixture, *VelaService) {
	t.Helper()
	f := newExecutionFixture(t)
	keys, err := credentials.New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := privacy.Load(keys)
	if err != nil {
		t.Fatal(err)
	}
	config, _ := settings.Snapshot()
	if config.Enabled || !config.Secrets || config.RestoreTools {
		t.Fatal("隐私默认值错误")
	}
	config.Enabled = true
	config.Words = []string{"AcmePrivate"}
	config.Actions["PRIVATE_KEY"] = "block"
	if err = settings.Save(config); err != nil {
		t.Fatal(err)
	}
	settings, err = privacy.Load(keys)
	if err != nil {
		t.Fatal(err)
	}
	history, err := records.NewWithDetails(f.catalog.DB(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.execution.Executor.Records = history
	f.execution.Executor.Privacy = settings
	return f, &VelaService{privacy: settings, records: history}
}

// TestPrivacyGateway 验证真实重试、工具外文本还原、归档、拦截与统计去重。
func TestPrivacyGateway(t *testing.T) {
	f, s := privacyFixture(t)
	var calls atomic.Int32
	var first atomic.Value
	f.handle = func(w http.ResponseWriter, r *http.Request, b map[string]any) {
		msg := b["messages"].([]any)[0].(map[string]any)["content"].(string)
		if strings.Contains(msg, "AcmePrivate") || strings.Count(msg, "{{TERM_") != 10 {
			t.Error("上游正文未保护")
		}
		if calls.Add(1) == 1 {
			first.Store(msg)
			w.WriteHeader(502)
			fmt.Fprint(w, `{"error":{"message":"AcmePrivate"}}`)
			return
		}
		if msg != first.Load() {
			t.Error("重试占位符变化")
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, msg)
	}
	base := startCompatibilityGateway(t, f)
	send := func(content string) (int, string) {
		body, _ := json.Marshal(map[string]any{"model": "logical-model", "messages": []any{map[string]string{"role": "user", "content": content}}})
		code, data := compatibilityRequest(t, base, "/v1/chat/completions", string(body), nil)
		return code, string(data)
	}
	if code, text := send(strings.Repeat("AcmePrivate ", 10)); code != 200 || strings.Count(text, "AcmePrivate") != 10 {
		t.Fatal(code, text)
	}
	if code, _ := send("-----BEGIN PRIVATE KEY-----\nfixture\n-----END PRIVATE KEY-----"); code != 400 || calls.Load() != 2 {
		t.Fatal(code, calls.Load())
	}
	ctx := context.Background()
	p, err := s.PrivacyStats(ctx, 0, time.Now().Add(time.Minute).UnixMilli(), 1)
	if err != nil || p.Total != 2 || p.Requests != 1 || p.Blocked != 1 || p.Hits != 11 || p.Kinds["TERM"] != 10 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, row := range p.Rows {
		d, err := s.RequestRecord(ctx, row.ID)
		if err != nil || d.Privacy.Distinct != 1 || d.Client.RequestBody == "" || d.Client.PrivacyComparison != nil {
			t.Fatal(err, d)
		}
		store, err := s.recordStore()
		if err != nil {
			t.Fatal(err)
		}
		saved, err := store.Get(ctx, row.ID)
		if err != nil || saved.Client == nil || saved.Client.PrivacyComparison == nil || len(saved.Client.PrivacyComparison.Items) == 0 {
			t.Fatal(err, saved)
		}
		data, _ := json.Marshal(d)
		if strings.Contains(string(data), "AcmePrivate") || strings.Contains(string(data), "BEGIN PRIVATE KEY") {
			t.Error("上游错误或归档保留原文")
		}
	}
	normal := p.Rows[len(p.Rows)-1]
	trace, err := s.PrivacyTrace(ctx, normal.ID)
	if err != nil || trace.State != "available" || len(trace.Comparisons) == 0 {
		t.Fatalf("消息对照读取失败: %+v %v", trace, err)
	}
	reveal, err := s.RevealPrivacyComparison(ctx, normal.ID, 0)
	if err != nil || reveal.Available == 0 || reveal.Missing != 0 || !strings.Contains(strings.Join(reveal.Values, " "), "AcmePrivate") {
		t.Fatalf("当前会话原值还原失败: %+v %v", reveal, err)
	}
	if err = s.ClearPrivacy(); err != nil {
		t.Fatal(err)
	}
	reveal, err = s.RevealPrivacyComparison(ctx, normal.ID, 0)
	if err != nil || reveal.Available != 0 || reveal.Missing == 0 {
		t.Fatalf("清理映射后仍返回原值: %+v %v", reveal, err)
	}
}

// TestPrivacyWebSocket 验证真实双端 WS 上跨事件拆分的占位符。
func TestPrivacyWebSocket(t *testing.T) {
	f, _ := privacyFixture(t)
	enableWebSocket(t, f, true)
	f.handle = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		_, data, err := conn.Read(ctx)
		var req struct{ Input string }
		if err != nil || json.Unmarshal(data, &req) != nil || !strings.HasPrefix(req.Input, "{{TERM_") {
			t.Error("WS 未脱敏")
			return
		}
		for _, d := range []string{req.Input[:7], req.Input[7:]} {
			writeSocketJSON(t, ctx, conn, map[string]any{"type": "response.output_text.delta", "delta": d})
		}
		writeSocketJSON(t, ctx, conn, map[string]any{"type": "response.completed", "response": map[string]any{"id": "resp-test", "status": "completed", "output": []any{}}})
	}
	conn := dialGatewaySocket(t, startCompatibilityGateway(t, f))
	socketSend(t, conn, `{"type":"response.create","model":"logical-model","input":"AcmePrivate"}`)
	a, b := socketReceive(t, conn), socketReceive(t, conn)
	if fmt.Sprint(a["delta"], b["delta"]) != "AcmePrivate" || socketReceive(t, conn)["type"] != "response.completed" {
		t.Fatal(a, b)
	}
}

// TestPrivacyEndpoints 通过本机 HTTP 网关检查生成、压缩、计数以及流事件，不使用厂商账户。
func TestPrivacyEndpoints(t *testing.T) {
	for _, tc := range []struct {
		// path、input、reply 是不同原生协议的最小往返正文。
		path, input, reply string
	}{
		{"/v1/responses", `{"model":"logical-model","input":"AcmePrivate"}`, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"REF"}]}]}`},
		{"/v1/responses/compact", `{"model":"logical-model","input":[{"role":"user","content":"AcmePrivate"}]}`, `{"object":"response.compaction","output":[{"type":"compaction","encrypted_content":"sealed-owned"}]}`},
		{"/v1/messages", `{"model":"logical-model","messages":[{"role":"user","content":"AcmePrivate"}]}`, `{"type":"message","content":[{"type":"text","text":"REF"}],"stop_reason":"end_turn"}`},
		{"/v1/messages/count_tokens", `{"model":"logical-model","messages":[{"role":"user","content":"AcmePrivate"}]}`, `{"input_tokens":12}`},
		{"/v1beta/models/logical-model:generateContent", `{"contents":[{"parts":[{"text":"AcmePrivate"}]}]}`, `{"candidates":[{"content":{"parts":[{"text":"REF"}]},"finishReason":"STOP"}]}`},
		{"/v1beta/models/logical-model:countTokens", `{"contents":[{"parts":[{"text":"AcmePrivate"}]}]}`, `{"totalTokens":12}`},
		{"/v1/chat/completions", `{"model":"logical-model","stream":true,"messages":[{"role":"user","content":"AcmePrivate"}]}`, "data: {\"choices\":[{\"delta\":{\"content\":\"REF\"}}]}\n\ndata: [DONE]\n\n"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f, _ := privacyFixture(t)
			f.handle = func(w http.ResponseWriter, r *http.Request, b map[string]any) {
				raw, _ := json.Marshal(b)
				text := string(raw)
				i := strings.Index(text, "{{TERM_")
				if i < 0 || strings.Contains(text, "AcmePrivate") {
					t.Error("上游未收到保护文本")
					return
				}
				alias, _, _ := strings.Cut(text[i:], "}}")
				if strings.HasPrefix(tc.reply, "data:") {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				fmt.Fprint(w, strings.ReplaceAll(tc.reply, "REF", alias+"}}"))
			}
			code, data := compatibilityRequest(t, startCompatibilityGateway(t, f), tc.path, tc.input, nil)
			if code != 200 || strings.Contains(tc.reply, "REF") && !strings.Contains(string(data), "AcmePrivate") {
				t.Fatal(code, string(data))
			}
		})
	}
}

// TestToolPreview 比较本机模拟的云端文本和工具参数，拦截时没有可执行内容。
func TestToolPreview(t *testing.T) {
	s := new(VelaService)
	c := privacy.Config{Environment: true, Secrets: true}
	for _, path := range []string{`C:\Users\小明\商城系统\config.json`, "/Users/小明/商城系统/config.json", "/home/小明/商城系统/config.json"} {
		text := path + "\n密码" + "为 " + "DemoOnly42"
		result, err := s.PreviewPrivacy(c, text)
		if err != nil || strings.Contains(result.Text, "小明") || strings.Contains(result.Text, "商城系统") || !strings.Contains(result.ToolText, path) || strings.Contains(result.ToolText, "DemoOnly42") || result.Summary.Hits != 3 {
			t.Fatalf("路径或凭据策略不符 %v %v", err, result.Summary.Kinds)
		}
	}
	c.ToolRestore = map[string]string{}
	p, err := s.PreviewPrivacy(c, "/Users/小明/商城系统/file")
	if err != nil || p.Text != p.ToolText {
		t.Fatal("禁用还原失效")
	}
	c.ToolRestore["PASSWORD"] = "restore"
	text := "密码" + "为 " + "DemoOnly42"
	p, err = s.PreviewPrivacy(c, text)
	if err != nil || p.Text == text || p.ToolText != text {
		t.Fatal("指定类型还原失效")
	}
	c.Actions = map[string]string{"PASSWORD": "block"}
	p, err = s.PreviewPrivacy(c, text)
	if err != nil || !p.Summary.Blocked || p.ToolText != "" {
		t.Fatal("拦截时不应模拟工具调用")
	}
}
