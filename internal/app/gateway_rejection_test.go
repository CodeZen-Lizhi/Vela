package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/CodeZen-Lizhi/vela/internal/records"
)

// TestGatewayRejectionHistory 经真实 HTTP 校验拒绝请求的唯一记录、身份筛选、脱敏快照与失败累计。
func TestGatewayRejectionHistory(t *testing.T) {
	const unknown = "audit-missing-model-xyz"
	const invalid = "wrong-audit-credential"
	for _, tc := range []struct {
		// name、path、body 是请求场景和原始输入；status、reason、modelID 为预期客户端状态、诊断和目录归属。
		name, path, body string
		status           int
		reason, modelID  string
	}{
		{"auth", "/v1/chat/completions", `{"model":"logical-model","messages":[{"content":"wrong-audit-credential"}]}`, 401, "访问密钥无效", "model-1"},
		{"missing", "/v1/chat/completions", `{"model":"audit-missing-model-xyz","temperature":0.2}`, 404, "模型不存在", ""},
		{"kind", "/v1/chat/completions", `{"model":"logical-model"}`, 404, "不支持当前业务类型", "model-1"},
		{"internal-id", "/v1/chat/completions", `{"model":"model-1"}`, 404, "模型不存在", "model-1"},
		{"malformed", "/v1/chat/completions", `{"model":`, 400, "JSON", ""},
		{"empty", "/v1/chat/completions", `{"messages":[]}`, 400, "model 为必填字段", ""},
		{"video", "/v1/videos", `{"model":"logical-model"}`, 404, "不支持当前业务类型", "model-1"},
		{"action", "/v1beta/models/audit-missing-model-xyz:invalid", `{}`, 404, "不支持的 Gemini", ""},
		{"realtime", "/v1/realtime?model=audit-missing-model-xyz", "", 404, "不在 Vela", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			kind := "chat"
			if tc.name == "kind" {
				kind = "image"
			}
			f := nativeFixture(t, kind, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
			base := startCompatibilityGateway(t, f)
			path := tc.path
			method := http.MethodPost
			if tc.name == "realtime" {
				method = http.MethodGet
			} else {
				path += "?diagnostic=never-store-this"
			}
			req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer gateway-test-key")
			if tc.name == "auth" {
				req.Header.Set("Authorization", "Bearer "+invalid)
			}
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != tc.status || calls.Load() != 0 {
				t.Fatalf("status=%d calls=%d", res.StatusCode, calls.Load())
			}
			history := f.execution.Executor.Records
			ctx := context.Background()
			page, err := history.Query(ctx, records.Query{})
			if err != nil || len(page.Records) != 1 || page.Summary.Local != 1 {
				t.Fatalf("拒绝记录数量错误: %+v %v", page.Summary, err)
			}
			r, err := history.Get(ctx, page.Records[0].ID)
			if err != nil || r.State != "local" || r.Source != "business" || len(r.Attempts) != 0 || r.ProviderID != "" || r.ProviderName != "" || r.KeyID != "" || r.KeyName != "" || r.ModelID != tc.modelID || r.Method != method || r.Path != req.URL.Path || !strings.Contains(r.Error, tc.reason) || r.Client == nil {
				t.Fatalf("拒绝记录身份错误: %+v %v", r, err)
			}
			raw, err := json.Marshal(r)
			if err != nil || strings.Contains(string(raw), invalid) || strings.Contains(string(raw), "never-store-this") || !strings.Contains(r.Client.RequestHeaders, "[REDACTED]") {
				t.Fatal("客户端凭据或查询参数未脱敏", err)
			}
			if tc.name == "auth" && !strings.Contains(r.Client.RequestBody, "logical-model") {
				t.Fatal("鉴权失败缺少请求快照")
			}
			if strings.Contains(tc.body, unknown) || strings.Contains(path, unknown) {
				found, err := history.Query(ctx, records.Query{Search: unknown})
				if err != nil || len(found.Records) != 1 || found.Records[0].Model != unknown || len(found.Models) != 0 {
					t.Fatalf("未知调用名搜索或筛选错误: %+v %v", found, err)
				}
			}
			if tc.modelID != "" {
				filtered, err := history.List(ctx, records.Query{ModelID: tc.modelID})
				if err != nil || len(filtered.Records) != 1 || filtered.Records[0].ID != r.ID {
					t.Fatal("已知模型筛选缺少拒绝记录", err)
				}
			}
			snapshot, err := history.Overview(ctx)
			if err != nil || len(snapshot.Rows) != 1 || snapshot.Rows[0].Metrics.Failed != 1 || snapshot.Rows[0].Metrics.UnknownCost != 0 {
				t.Fatal(snapshot, err)
			}
			if tc.modelID == "" && snapshot.Rows[0].ModelName != "未知模型" {
				t.Fatal("前置拒绝不应冒充已删除模型")
			}
		})
	}
}

// TestGatewayRejectedWebSocketTurn 验证连接内被拒的轮次独立留痕，不伪造上游响应。
func TestGatewayRejectedWebSocketTurn(t *testing.T) {
	f := nativeFixture(t, "chat", func(w http.ResponseWriter, r *http.Request) { t.Error("前置拒绝不应出站") })
	conn := dialGatewaySocket(t, startCompatibilityGateway(t, f))
	socketSend(t, conn, `{"type":"response.create","model":"missing-ws"}`)
	if event := socketReceive(t, conn); event["type"] != "error" {
		t.Fatalf("预期拒绝事件: %v", event)
	}
	page, err := f.execution.Executor.Records.Query(t.Context(), records.Query{Search: "missing-ws"})
	if err != nil || len(page.Records) != 1 || page.Records[0].Transport != "websocket" || page.Records[0].State != "local" || len(page.Models) != 0 {
		t.Fatal(page, err)
	}
}
