package app

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/records"
	"github.com/coder/websocket"
)

// waitTierRecords 等待真实网关请求收尾并从 SQLite 重读，避免把已收到客户端终态当作记录已落库。
func waitTierRecords(t *testing.T, history *records.Store, count int) []records.Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		page, err := history.Query(context.Background(), records.Query{})
		if err != nil {
			t.Fatal(err)
		}
		finished := len(page.Records) == count
		for _, row := range page.Records {
			finished = finished && row.State == "success"
		}
		if finished {
			return page.Records
		}
		if time.Now().After(deadline) {
			t.Fatalf("请求未完成落库: %+v", page.Records)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFastRecordsHTTP 验证鉴权网关识别 priority 并按 fast 价格结算，响应 default 不覆盖客户端选择。
func TestFastRecordsHTTP(t *testing.T) {
	f := newExecutionFixture(t)
	// 真实模型仅提供 fast 价格，路由头 priority 必须按别名结算。
	if _, err := f.catalog.DB().Exec(`UPDATE models SET document=json_set(document,'$.pricing',json('{"base":[{"key":"input","price":2},{"key":"output","price":10}],"modes":[{"name":"fast","rates":[{"key":"input","price":4},{"key":"output","price":20}]}]}')) WHERE id='model-1'`); err != nil {
		t.Fatal(err)
	}
	history, err := records.New(f.catalog.DB())
	if err != nil {
		t.Fatal(err)
	}
	f.execution.Executor.Records = history
	f.handle = func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		if r.Header.Get("X-Codex-Routing-Hint") != "model=logical-model;tier=priority" {
			t.Error("路由提示头未经过网关到达上游")
		}
		if body["service_tier"] != nil {
			t.Error("请求记录不应向真实正文注入档位")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-http-fast\",\"status\":\"completed\",\"service_tier\":\"default\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":2}}}\n\n")
	}
	base := startCompatibilityGateway(t, f)
	status, response := compatibilityRequest(t, base, "/v1/responses", `{"model":"logical-model","input":"hi","stream":true}`, http.Header{"X-Codex-Routing-Hint": {"model=logical-model;tier=priority"}})
	if status != http.StatusOK || !strings.Contains(string(response), `"service_tier":"default"`) {
		t.Fatalf("响应错误: %d %s", status, response)
	}
	rows := waitTierRecords(t, history, 1)
	if rows[0].Tier != "priority" {
		t.Fatalf("HTTP Fast 未被识别: %q", rows[0].Tier)
	}
	if rows[0].Cost == nil || rows[0].StandardCost == nil || math.Abs(*rows[0].Cost-0.00008) > 1e-12 || math.Abs(*rows[0].StandardCost-0.00008) > 1e-12 {
		t.Fatalf("HTTP priority 未使用 fast 计价: cost=%v standard=%v", rows[0].Cost, rows[0].StandardCost)
	}
}

// TestFastRecordsWebSocket 验证同一真实双端连接逐轮识别 Fast、标准、Fast，消息明确选择优先于旧握手头。
func TestFastRecordsWebSocket(t *testing.T) {
	f := newExecutionFixture(t)
	enableWebSocket(t, f, true)
	history, err := records.New(f.catalog.DB())
	if err != nil {
		t.Fatal(err)
	}
	f.execution.Executor.Records = history
	f.handle = func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		for i := 0; i < 3; i++ {
			if _, _, err := conn.Read(ctx); err != nil {
				t.Error(err)
				return
			}
			output := []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": "ok"}}}}
			writeSocketJSON(t, ctx, conn, map[string]any{"type": "response.completed", "response": map[string]any{"id": fmt.Sprintf("resp-fast-%d", i), "status": "completed", "service_tier": "default", "output": output, "usage": map[string]any{"input_tokens": 10, "output_tokens": 2}}})
		}
	}
	base := startCompatibilityGateway(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization":        {"Bearer gateway-test-key"},
		"X-Codex-Routing-Hint": {"model=logical-model;tier=priority"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for i, body := range []string{
		`{"type":"response.create","model":"logical-model","input":"first"}`,
		`{"type":"response.create","model":"logical-model","previous_response_id":"resp-fast-0","input":[],"service_tier":"default"}`,
		`{"type":"response.create","model":"logical-model","previous_response_id":"resp-fast-1","input":[],"service_tier":"priority"}`,
	} {
		socketSend(t, conn, body)
		if event := socketReceive(t, conn); event["type"] != "response.completed" {
			t.Fatalf("第 %d 轮失败: %+v", i+1, event)
		}
		waitTierRecords(t, history, i+1)
	}
	rows := waitTierRecords(t, history, 3)
	for i, want := range []string{"priority", "default", "priority"} {
		if rows[i].Tier != want || rows[i].Transport != "websocket" {
			t.Fatalf("第 %d 条记录档位或传输错误: %q / %q", i+1, rows[i].Tier, rows[i].Transport)
		}
		detail, err := history.Get(context.Background(), rows[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.Tier != want || len(detail.Attempts) != 1 || detail.Attempts[0].Payload == nil || !strings.Contains(detail.Attempts[0].Payload.ResponseBody, `"service_tier":"default"`) {
			t.Fatal("请求档位或上游响应原文未独立保留")
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Fatalf("预期复用同一物理连接，实际握手 %d 次", len(f.calls))
	}
}
