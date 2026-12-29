package records

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestPreludeFailureDoesNotPolluteSuccessfulSettlement 验证 HTTP 200 前奏后断流/失败再切换成功时，逻辑用量与费用不被前序失败清空或重复累加。
func TestPreludeFailureDoesNotPolluteSuccessfulSettlement(t *testing.T) {
	// 场景 A：Responses 前序返回 200 只有 response.created 前奏、缺少终态 usage，切到备用成功后逻辑总账保持可用。
	s, _ := fixture(t)
	ctx, finish, err := s.Begin(context.Background(), Input{ModelID: "m1", Protocol: "openai:responses", Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	// 尝试 1：HTTP 200 但只有前奏，执行器随后返回缺少终态错误
	target1 := WithTarget(ctx, Target{ProviderID: "p1", KeyID: "k1", Multiplier: ptrF(1)})
	req1, _ := http.NewRequestWithContext(target1, "POST", "http://upstream.local/v1/responses", strings.NewReader("{}"))
	upstream1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\n")
	}))
	defer upstream1.Close()
	req1.URL.Host = strings.TrimPrefix(upstream1.URL, "http://")
	req1.Host = req1.URL.Host
	resp1, err := (&http.Client{Transport: &Transport{}}).Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp1.Body)
	resp1.Body.Close()
	if err := AttemptResult(target1, errors.New("上游流式响应错误或缺少有效终态")); err != nil {
		t.Fatal(err)
	}

	// 尝试 2：备用成功，写出有效文本并返回完整 usage
	target2 := WithTarget(ctx, Target{ProviderID: "p2", KeyID: "k2", Multiplier: ptrF(1)})
	req2, _ := http.NewRequestWithContext(target2, "POST", "http://upstream.local/v1/responses", strings.NewReader("{}"))
	upstream2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"完整回答\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r2\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"完整回答\"}]}],\"usage\":{\"input_tokens\":1000,\"output_tokens\":50,\"total_tokens\":1050}}}\n\n")
	}))
	defer upstream2.Close()
	req2.URL.Host = strings.TrimPrefix(upstream2.URL, "http://")
	req2.Host = req2.URL.Host
	resp2, err := (&http.Client{Transport: &Transport{}}).Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(Writer(target2, io.Discard), resp2.Body)
	resp2.Body.Close()
	if err := finish(nil); err != nil {
		t.Fatal(err)
	}
	page, _ := s.Query(context.Background(), Query{})
	d, _ := s.Get(context.Background(), page.Records[0].ID)
	if d.State != "success" || d.Usage == nil || d.Usage.Context != 1000 || d.Usage.Output != 50 || d.Cost == nil || d.UnknownCosts != 0 {
		t.Fatalf("前奏断流不得清空后序成功用量费用: %+v", d)
	}

	// 场景 B：Anthropic message_start 占位 output_tokens=1 后断流，再切成功不得混入占位 token 或前序输入 Token。
	s2, _ := fixture(t)
	ctx2, finish2, err := s2.Begin(context.Background(), Input{ModelID: "m1", Protocol: "claude:messages", Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	// 尝试 1：只收到 message_start (input=20000, output=1)
	targetB1 := WithTarget(ctx2, Target{ProviderID: "p1", KeyID: "k1", Multiplier: ptrF(1)})
	attemptB(ctx2, targetB1, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"usage\":{\"input_tokens\":20000,\"output_tokens\":1}}}\n\n", errors.New("上游流式响应错误或缺少有效终态"))
	// 尝试 2：完整成功 input=20000, output=50
	targetB2 := WithTarget(ctx2, Target{ProviderID: "p2", KeyID: "k2", Multiplier: ptrF(1)})
	attemptB(ctx2, targetB2, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"m2\",\"usage\":{\"input_tokens\":20000,\"output_tokens\":1}}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":50}}\n\ndata: {\"type\":\"message_stop\"}\n\n", nil)
	if err := finish2(nil); err != nil {
		t.Fatal(err)
	}
	page2, _ := s2.Query(context.Background(), Query{})
	d2, _ := s2.Get(context.Background(), page2.Records[0].ID)
	if d2.Usage == nil || d2.Usage.Input != 20000 || d2.Usage.Context != 20000 || d2.Usage.Output != 50 || d2.Cost == nil {
		t.Fatalf("Anthropic 前序占位用量混入成功总账: %+v", d2)
	}
	// 单次尝试详情里尝试 2 的用量仍应完整保留
	if len(d2.Attempts) != 2 || d2.Attempts[1].Usage == nil || d2.Attempts[1].Usage.Input != 20000 || d2.Attempts[1].Usage.Output != 50 {
		t.Fatalf("尝试详情用量丢失: %+v", d2.Attempts)
	}
}

func ptrF(f float64) *float64 { return &f }

func attemptB(parent, target context.Context, body string, runErr error) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, body)
	}))
	defer upstream.Close()
	req, _ := http.NewRequestWithContext(target, "POST", upstream.URL+"/v1/messages", strings.NewReader("{}"))
	resp, err := (&http.Client{Transport: &Transport{}}).Do(req)
	if err != nil {
		return
	}
	w := io.Discard
	if runErr == nil {
		w = Writer(target, io.Discard)
	}
	io.Copy(w, resp.Body)
	resp.Body.Close()
	_ = AttemptResult(target, runErr)
	_ = parent
}

// TestStreamCaptureSaveTimeoutUnderDBLock 验证出站前登记遇到唯一连接被占用时有限超时中止，而非永久阻塞。
func TestStreamCaptureSaveTimeoutUnderDBLock(t *testing.T) {
	s, catalog := fixture(t)
	ctx, _, err := s.Begin(context.Background(), Input{ModelID: "m1", Protocol: "openai:chat"})
	if err != nil {
		t.Fatal(err)
	}
	tx2, err := catalog.DB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()
	ctx = WithTarget(ctx, Target{KeyID: "k-timeout"})

	req, _ := http.NewRequestWithContext(ctx, "POST", "http://upstream.local/v1/chat/completions", strings.NewReader(`{"model":"m1"}`))
	start := time.Now()
	tr := &Transport{}
	_, err = tr.RoundTrip(req)
	elapsed := time.Since(start)
	var localErr *LocalError
	if err == nil || !errors.As(err, &localErr) {
		t.Fatalf("数据库忙时出站前应返回 LocalError: %v", err)
	}
	if elapsed < 2500*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("出站前写库超时预算应在 3 秒左右，实际 %v", elapsed)
	}
}

// TestSettlementRepairV2FixesV1ContaminatedRecords 验证 v1 标记下的 200 前奏断流污染记录被 v2 修复且不重复调整累计。
func TestSettlementRepairV2FixesV1ContaminatedRecords(t *testing.T) {
	s, catalog := fixture(t)
	one := 1.0
	started := s.now().UnixMilli()
	usage := &Usage{Input: 1000, Context: 1000, Output: 50}
	cost := 0.0024
	// 先按正确结算落库（建立 request_totals 基线），再模拟 v1 污染后的脏记录与脏累计。
	r := Record{
		ID: "prelude-v2", StartedAt: started, EndedAt: started + 30000, DurationMillis: 30000,
		ModelID: "m1", Model: "logical", ModelName: "测试模型", ProviderID: "p2", Protocol: "openai:responses", Stream: true,
		State: "success", Execution: "transfer", Usage: usage, Cost: &cost,
		Attempts: []Attempt{
			{Target: Target{ProviderID: "p1", KeyID: "k1", Multiplier: &one}, Number: 1, Status: 200, StartedAt: started, DurationMillis: 200, Error: "上游流式响应错误或缺少有效终态"},
			{Target: Target{ProviderID: "p2", KeyID: "k2", Multiplier: &one}, Number: 2, Status: 200, StartedAt: started + 300, DurationMillis: 29700, Usage: usage, Cost: &cost},
		},
	}
	if err := s.save(context.Background(), r, true); err != nil {
		t.Fatal(err)
	}
	dirty := r
	dirty.Usage, dirty.Cost, dirty.Charges, dirty.UnknownCosts = nil, nil, []Charge{}, 1
	rawDirty, _ := json.Marshal(dirty)
	if _, err := s.db.Exec(`UPDATE request_records SET document=?, usage_known=0, cost=NULL WHERE id=?`, string(rawDirty), r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE request_totals SET tokens=0, cost=0, unknown_cost=1 WHERE day=?`, timeDay(s, started)); err != nil {
		t.Fatal(err)
	}
	// 模拟从 v1 环境升级：v1 标记已存在，v2 标记尚未写入。
	s.db.Exec(`DELETE FROM settings WHERE name=?`, settlementRepairMarker)
	s.db.Exec(`INSERT OR REPLACE INTO settings(name,document) VALUES('records-settlement-repair-v1','done')`)

	// 重新走一次启动迁移
	s2, err := New(catalog.DB())
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.Get(context.Background(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Usage == nil || got.Usage.Context != 1000 || got.Usage.Output != 50 || got.Cost == nil || got.UnknownCosts != 0 {
		t.Fatalf("v2 未修复被污染的结算: %+v", got)
	}
	var tokens int64
	var unknownCost int
	if err := s2.db.QueryRow(`SELECT tokens, unknown_cost FROM request_totals WHERE day=?`, timeDay(s2, started)).Scan(&tokens, &unknownCost); err != nil {
		t.Fatal(err)
	}
	if tokens != 1050 || unknownCost != 0 {
		t.Fatalf("request_totals 差量未正确修正: tokens=%d unknownCost=%d", tokens, unknownCost)
	}
	// 重复打开幂等
	if _, err := New(catalog.DB()); err != nil {
		t.Fatal(err)
	}
	s2.db.QueryRow(`SELECT tokens, unknown_cost FROM request_totals WHERE day=?`, timeDay(s2, started)).Scan(&tokens, &unknownCost)
	if tokens != 1050 || unknownCost != 0 {
		t.Fatalf("重复打开导致累计重复累加: tokens=%d unknownCost=%d", tokens, unknownCost)
	}
}
