package app

import (
	"context"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/records"
	"github.com/CodeZen-Lizhi/vela/internal/scheduling"
)

// TestGatewayDeliverySettlement 通过真实网关、模拟上游与隔离 SQLite 核对交付、重试和断流结算。
func TestGatewayDeliverySettlement(t *testing.T) {
	for _, tc := range []struct {
		// name、status 指定场景和客户端状态，stream、retry 控制流式与前序限流。
		name          string
		status        int
		stream, retry bool
	}{
		{"limited", 429, false, false}, {"server-error", 500, false, false}, {"standard", 200, false, true}, {"stream", 200, true, true}, {"partial", 200, true, false}, {"prelude", 200, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			f := nativeFixture(t, "chat", func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if tc.status >= 400 || tc.retry && n == 1 {
					if tc.status == 500 {
						w.WriteHeader(500)
					} else {
						w.Header().Set("Retry-After", "30")
						w.WriteHeader(429)
					}
					io.WriteString(w, `{"error":{"message":"limited"},"usage":{"prompt_tokens":99,"completion_tokens":99}}`)
					return
				}
				if !tc.stream {
					time.Sleep(15 * time.Millisecond)
					io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":5}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.name == "prelude" {
					io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"instructions\":\""+strings.Repeat("x", 600000)+"\"}}\n\nevent: error\ndata: {\"error\":{\"message\":\"bad\"}}\n\n")
					return
				}
				io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
				w.(http.Flusher).Flush()
				time.Sleep(20 * time.Millisecond)
				io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":5}}\n\n")
				if tc.name != "partial" {
					io.WriteString(w, "data: [DONE]\n\n")
				}
			})
			if _, err := f.catalog.DB().Exec(`UPDATE models SET document=json_set(document,'$.pricing',json('{"base":[{"key":"input","unit":"million_tokens","price":2},{"key":"output","unit":"million_tokens","price":8}]}'))`); err != nil {
				t.Fatal(err)
			}
			path, body := "/v1/chat/completions", `{"model":"logical-model","messages":[]}`
			if tc.stream {
				body = `{"model":"logical-model","messages":[],"stream":true}`
			}
			if tc.name == "prelude" {
				path, body = "/v1/responses", `{"model":"logical-model","input":"hello","stream":true}`
			}
			status, raw := compatibilityRequest(t, startCompatibilityGateway(t, f), path, body, nil)
			if status != tc.status || len(raw) == 0 {
				t.Fatalf("status=%d bytes=%d calls=%d", status, len(raw), calls.Load())
			}
			page, err := f.execution.Executor.Records.Query(context.Background(), records.Query{})
			if err != nil || len(page.Records) != 1 {
				t.Fatal(err)
			}
			r := page.Records[0]
			snapshot, err := f.execution.Executor.Records.Overview(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var first, rate float64
			if tc.retry || tc.name == "partial" {
				first = 1
			}
			if tc.retry {
				rate = 1
			}
			for _, keyRows := range []bool{false, true} {
				var firstCount, rateCount float64
				for _, row := range snapshot.Rows {
					if (row.KeyID != "") == keyRows {
						firstCount += row.Metrics.FirstByteCount
						rateCount += row.Metrics.OutputRateCount
					}
				}
				if firstCount != first || rateCount != rate {
					t.Fatalf("Key维度=%t 首字样本=%v 速度样本=%v", keyRows, firstCount, rateCount)
				}
			}
			if tc.status >= 400 || tc.name == "prelude" {
				if r.State != "failed" || r.FirstByteMillis != nil || r.OutputRate != nil || r.Usage != nil || r.Cost != nil || r.StandardCost != nil {
					t.Fatalf("错误或前奏污染结算: %+v", r)
				}
				return
			}
			d, err := f.execution.Executor.Records.Get(context.Background(), r.ID)
			if err != nil || len(d.Attempts) == 0 {
				t.Fatal(err)
			}
			a := d.Attempts[len(d.Attempts)-1]
			if tc.retry && (len(d.Attempts) < 2 || d.Attempts[0].Status != 429 || a.KeyID == d.Attempts[0].KeyID) {
				t.Fatalf("未换 Key: %+v", d.Attempts)
			}
			if r.FirstByteMillis == nil || a.FirstByteMillis == nil || *r.FirstByteMillis != a.StartedAt-r.StartedAt+*a.FirstByteMillis || r.Usage == nil || r.Usage.Input != 12 || r.Usage.Output != 5 || r.Cost == nil || r.StandardCost == nil || math.Abs(*r.Cost-0.000064) > 1e-12 || math.Abs(*r.StandardCost-0.000064) > 1e-12 {
				t.Fatalf("交付结算错误: %+v usage=%+v attempts=%+v", r, r.Usage, d.Attempts)
			}
			if tc.name == "partial" {
				if r.State != "failed" || r.OutputRate != nil {
					t.Fatal("断流不应生成速度")
				}
			} else if r.State != "success" || r.OutputRate == nil {
				t.Fatal("未结算成功响应速度")
			}
		})
	}
}

// TestGatewayAdmissionHistory 验证冷却备用 Key 不覆盖在用 Key 的真实结果，熔断后的本地拦截可追溯。
func TestGatewayAdmissionHistory(t *testing.T) {
	for _, status := range []int{200, 429} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx := context.Background()
			var calls atomic.Int32
			f := nativeFixture(t, "chat", func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if status == 429 {
					w.Header().Set("Retry-After", "15")
					w.WriteHeader(429)
					_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"too many"}}`)
					return
				}
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
			})
			executor := f.execution.Executor
			candidates, err := executor.Source.Candidates(ctx, f.request())
			if err != nil || len(candidates) != 2 {
				t.Fatalf("候选数量=%d err=%v", len(candidates), err)
			}
			// 主 Key 已冷却，备用只剩一分，真实 429 会同时触发冷却和熔断。
			if err = executor.Runtime.RestoreHealth([]scheduling.HealthRecord{
				{KeyID: candidates[0].Key.ID, CredentialVersion: candidates[0].CredentialVersion, Health: scheduling.KeyHealth{Score: 10, CooldownUntil: time.Now().Add(2 * time.Minute)}},
				{KeyID: candidates[1].Key.ID, CredentialVersion: candidates[1].CredentialVersion, Health: scheduling.KeyHealth{Score: 1}},
			}); err != nil {
				t.Fatal(err)
			}
			base := startCompatibilityGateway(t, f)
			request := f.request()
			code, body, header := compatibilityResponse(t, base, request.Path, string(request.Body), nil)
			if code != status || calls.Load() != 1 {
				t.Fatalf("status=%d calls=%d body=%s", code, calls.Load(), body)
			}
			page, err := executor.Records.Query(ctx, records.Query{})
			if err != nil || len(page.Records) != 1 {
				t.Fatal(err)
			}
			first := page.Records[0]
			if len(first.Attempts) != 1 || first.Attempts[0].KeyID != candidates[1].Key.ID || first.Attempts[0].Status != status {
				t.Fatalf("错误出站目标: %+v", first.Attempts)
			}
			if status == 200 {
				if first.State != "success" {
					t.Fatal(first.State)
				}
				return
			}
			if first.State != "failed" || first.Error != "上游返回状态 429" || !strings.Contains(string(body), first.Error) || header.Get("Retry-After") != "15" {
				t.Fatalf("错误来源不符: %s %s %s", first.Error, body, header)
			}
			code, body, header = compatibilityResponse(t, base, request.Path, string(request.Body), nil)
			wait, err := strconv.Atoi(header.Get("Retry-After"))
			if code != 503 || calls.Load() != 1 || err != nil || wait < 1 || wait > 60 {
				t.Fatalf("熔断拦截: status=%d calls=%d wait=%d body=%s", code, calls.Load(), wait, body)
			}
			page, err = executor.Records.Query(ctx, records.Query{States: []string{"local"}})
			if err != nil || len(page.Records) != 1 {
				t.Fatal(err)
			}
			local := page.Records[0]
			if len(local.Attempts) != 0 || local.CircuitSourceID != first.ID || len(local.Candidates) != 2 {
				t.Fatalf("本地记录错误: %+v", local)
			}
			for _, c := range local.Candidates {
				if c.Reason == "" || c.CircuitOpen && c.CircuitSourceID != first.ID {
					t.Fatalf("缺少阻断依据: %+v", c)
				}
			}
			source, err := executor.Records.Get(ctx, local.CircuitSourceID)
			if err != nil || source.State != "failed" || len(source.Attempts) != 1 || source.Attempts[0].Status != 429 || source.Attempts[0].Payload == nil || !strings.Contains(source.Attempts[0].Payload.ResponseBody, "too many") {
				t.Fatalf("熔断来源不可查: %+v %v", source, err)
			}
		})
	}
}
