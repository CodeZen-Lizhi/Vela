package records

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRequestTierFromClient 验证真实入口持久化识别路由头，正文优先且未知头、不相关协议不误报 Fast。
func TestRequestTierFromClient(t *testing.T) {
	for _, tc := range []struct {
		// name、body、hint、protocol 和 want 分别为场景、原正文、路由提示、协议和预期档位。
		name, body, hint, protocol, want string
	}{
		{"仅路由头", `{}`, "model=logical;tier=priority", "openai:responses", "priority"},
		{"旧 Fast 拼写", `{}`, "model=logical;tier=fast", "responses", "fast"},
		{"明确关闭覆盖握手头", `{"service_tier":"default"}`, "model=logical;tier=priority", "responses", "default"},
		{"消息开启覆盖握手头", `{"service_tier":"priority"}`, "model=logical;tier=default", "responses", "priority"},
		{"Chat Completions", `{}`, "model=logical;tier=priority", "openai:chat", "priority"},
		{"UltraFast", `{}`, "model=logical;tier=ultrafast", "responses", "ultrafast"},
		{"仅模型不是 Fast", `{}`, "model=logical", "responses", ""},
		{"未知档位不猜测", `{}`, "model=logical;tier=unknown", "responses", ""},
		{"冲突参数不猜测", `{}`, "model=logical;tier=priority;tier=default", "responses", ""},
		{"其他协议不使用 Codex 头", `{}`, "model=logical;tier=priority", "anthropic", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := fixture(t)
			headers := make(http.Header)
			headers.Set("X-Codex-Routing-Hint", tc.hint)
			_, finish, err := s.Begin(context.Background(), Input{ModelID: "m1", Protocol: tc.protocol, Body: []byte(tc.body), Headers: headers})
			if err != nil {
				t.Fatal(err)
			}
			if err := finish(nil); err != nil {
				t.Fatal(err)
			}
			page, err := s.Query(context.Background(), Query{})
			if err != nil || len(page.Records) != 1 {
				t.Fatalf("记录查询失败: %+v %v", page, err)
			}
			if got := page.Records[0].Tier; got != tc.want {
				t.Fatalf("请求档位 = %q，预期 %q", got, tc.want)
			}
		})
	}
}

// TestDiagnosticRequestTier 验证诊断出站的路由头及大正文档位可被采集，响应 default 不覆盖请求选择，转发正文不变。
func TestDiagnosticRequestTier(t *testing.T) {
	for _, tc := range []struct {
		// name、body、hint 和 want 为场景、实际出站正文、路由提示和预期档位。
		name, body, hint, want string
	}{
		{"仅路由头", `{"model":"upstream"}`, "model=upstream;tier=priority", "priority"},
		{"超出快照的档位", `{"model":"upstream","input":"` + strings.Repeat("x", captureLimit+64) + `","service_tier":"priority"}`, "", "priority"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := fixture(t)
			ctx, finish, err := s.Begin(context.Background(), Input{ModelID: "m1", Protocol: "openai:responses", Source: "modeltest"})
			if err != nil {
				t.Fatal(err)
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != tc.body || r.Header.Get("X-Codex-Routing-Hint") != tc.hint {
					t.Error("采集改变了实际转发内容", err)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"service_tier":"default","usage":{"input_tokens":10,"output_tokens":2}}`)
			}))
			defer upstream.Close()
			req, err := http.NewRequestWithContext(WithTarget(ctx, Target{}), http.MethodPost, upstream.URL, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Codex-Routing-Hint", tc.hint)
			client := &http.Client{Transport: &Transport{}}
			response, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, readErr := io.Copy(io.Discard, response.Body)
			closeErr := response.Body.Close()
			if readErr != nil || closeErr != nil {
				t.Fatalf("响应读取失败: %v %v", readErr, closeErr)
			}
			if err := finish(nil); err != nil {
				t.Fatal(err)
			}
			page, err := s.Query(context.Background(), Query{})
			if err != nil || len(page.Records) != 1 {
				t.Fatalf("记录查询失败: %+v %v", page, err)
			}
			detail, err := s.Get(context.Background(), page.Records[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if detail.Tier != tc.want || page.Records[0].Tier != tc.want {
				t.Fatalf("诊断档位丢失: 列表 %q，详情 %q，预期 %q", page.Records[0].Tier, detail.Tier, tc.want)
			}
			if len(detail.Attempts) != 1 || detail.Attempts[0].Payload == nil || !strings.Contains(detail.Attempts[0].Payload.ResponseBody, `"service_tier":"default"`) {
				t.Fatal("响应原始档位丢失")
			}
		})
	}
}
