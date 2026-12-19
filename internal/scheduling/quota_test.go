package scheduling

import (
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestQuotaFailures 用本地上游对照普通 402、结构化额度失败、限流和已提交的流式错误。
func TestQuotaFailures(t *testing.T) {
	const failed = `{"type":"response.failed","response":{"error":{"code":"billing_hard_limit_reached","type":"invalid_request_error"}}}`
	for _, tc := range []struct {
		// name、transport、status、body 指定本地上游行为，quota、committed 和 penalty 是最终结算预期。
		name, transport  string
		status           int
		body             string
		quota, committed bool
		penalty          Penalty
	}{
		{"plain-402", "http", 402, `{"error":{"message":"insufficient_quota"}}`, false, false, Heavy},
		{"quota-402", "http", 402, `{"error":{"code":"insufficient_quota"}}`, true, false, Heavy},
		{"quota-429", "http", 429, `{"error":{"status":429,"type":"insufficient_quota"}}`, true, false, Heavy},
		{"rate-limit", "http", 429, `{"error":{"code":"rate_limit_exceeded"}}`, false, false, Light},
		{"quota-200", "http", 200, `{"error":{"type":"credit_balance_too_low"}}`, true, false, Heavy},
		{"sse-402", "sse", 402, `{"error":{"code":"insufficient_quota"}}`, true, false, Heavy},
		{"sse-failed", "sse", 200, "data: " + failed + "\n\n", true, false, Heavy},
		{"sse-committed", "sse", 200, "data: " + `{"type":"response.output_text.delta","delta":"text"}` + "\n\ndata: " + failed + "\n\n", true, true, Heavy},
		{"ws-handshake", "ws", 402, `{"error":{"type":"credit_balance_too_low"}}`, true, false, Heavy},
		{"ws-failed", "ws", 101, failed, true, false, Heavy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := ExecutionRequest{Request: Request{Protocol: "openai:responses"}, Path: "/v1/responses", Body: []byte(`{}`), Stream: tc.transport != "http", RetrySafe: true}
			if tc.transport == "ws" {
				req.WebSocket = NewWebSocketSession()
				defer req.WebSocket.Close()
			}
			result, out, err := runRepairHTTP(t, req, func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 101 {
					conn, e := websocket.Accept(w, r, nil)
					if e != nil {
						t.Error(e)
						return
					}
					defer conn.CloseNow()
					if _, _, e = conn.Read(r.Context()); e != nil {
						t.Error(e)
						return
					}
					if e = conn.Write(r.Context(), websocket.MessageText, []byte(tc.body)); e != nil {
						t.Error(e)
					}
					return
				}
				if tc.transport == "sse" {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				w.Header().Set("Retry-After", "17")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			if err == nil || result.Outcome.QuotaExhausted != tc.quota || result.Outcome.Penalty != tc.penalty || result.Committed != tc.committed || result.Retryable == tc.committed || (len(out) > 0) != tc.committed {
				t.Fatalf("结算或重放边界错误 result=%+v err=%v", result, err)
			}
			if tc.status == 101 {
				if result.Status != 402 {
					t.Fatalf("WS 额度错误状态 %d", result.Status)
				}
			} else if result.Outcome.RetryAfter != 17*time.Second {
				t.Fatalf("丢失等待时间 %+v", result)
			}
		})
	}
}

// TestQuotaCooldown 验证单 Key 冷却不受迟到成功影响，到期只允许一次真实试探。
func TestQuotaCooldown(t *testing.T) {
	r, now := runtimeClock()
	c := runtimeCandidate("a", 0, 0, nil)
	late, err := r.Acquire(c)
	if err != nil {
		t.Fatal(err)
	}
	quota := classifyHTTP(429, []byte(`{"error":{"code":"insufficient_quota"}}`))
	finishRuntime(t, r, c, quota)
	late.Finish(Outcome{Success: true})
	h := r.Health("a", "v1")
	if h.Score != 8 || h.ConsecutiveRateLimits != 0 || h.Inflight != 0 || !h.CooldownUntil.Equal(now.Add(time.Minute)) {
		t.Fatalf("额度冷却异常 %+v", h)
	}
	if _, err := r.Acquire(c); !errors.Is(err, ErrCooldown) {
		t.Fatal(err)
	}
	other := c
	other.Key.ID = "b"
	finishRuntime(t, r, other, Outcome{Success: true})
	*now = h.CooldownUntil
	probe, err := r.Acquire(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Acquire(c); !errors.Is(err, ErrCircuit) {
		t.Fatal(err)
	}
	probe.Finish(Outcome{Success: true})
	if h = r.Health("a", "v1"); h.Score != 9 || !h.CooldownUntil.IsZero() {
		t.Fatalf("试探未恢复 %+v", h)
	}
	quota.RetryAfterSet = true
	for _, delay := range []time.Duration{0, 17 * time.Second, time.Hour} {
		quota.RetryAfter = delay
		finishRuntime(t, r, c, quota)
		h = r.Health("a", "v1")
		if !h.CooldownUntil.Equal(now.Add(min(delay, 600*time.Second))) {
			t.Fatalf("冷却时长错误 %+v", h)
		}
		*now = h.CooldownUntil
	}
}
