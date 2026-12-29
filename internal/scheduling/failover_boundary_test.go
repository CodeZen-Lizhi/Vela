package scheduling

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/models"
	"github.com/CodeZen-Lizhi/vela/internal/providers"
	"github.com/CodeZen-Lizhi/vela/internal/records"
)

func failoverBoundaryExecutor(t *testing.T, cands []Candidate) (*Executor, *records.Store) {
	t.Helper()
	dir := t.TempDir()
	catalog, err := models.Open(filepath.Join(dir, "test.sqlite"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { catalog.Close() })
	db := catalog.DB()
	pstore, _ := providers.New(db, nil)
	pstore.InitModels()
	pol, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.RestoreRuntime(context.Background(), NewRuntime()); err != nil {
		t.Fatal(err)
	}
	hist, err := records.New(db)
	if err != nil {
		t.Fatal(err)
	}
	runner := &HTTPRunner{Client: &http.Client{Transport: &records.Transport{Base: GatewayTransport(nil)}}}
	ex := &Executor{
		Policies: pol, Runtime: NewRuntime(),
		Source: &failoverSource{cands: cands},
		Runner: runner, Records: hist,
	}
	ex.Persist = func(ctx context.Context) error { return pol.SaveRuntime(ctx, ex.Runtime) }
	return ex, hist
}

type failoverSource struct{ cands []Candidate }

func (s *failoverSource) Candidates(context.Context, ExecutionRequest) ([]Candidate, error) {
	return s.cands, nil
}
func (s *failoverSource) Credential(context.Context, Candidate, ExecutionRequest) (string, error) {
	return "test-secret", nil
}

func failoverCandidate(id, url string, order int) Candidate {
	m := 1.0
	return Candidate{
		Provider:          providers.Provider{ID: id, Name: id, Enabled: true, URL: url, Request: providers.RequestPolicy{Attempts: 1}},
		Key:               providers.ProviderKey{ID: "key-" + id, ProviderID: id, Name: id, Enabled: true, HasSecret: true, Multiplier: &m},
		Model:             "m",
		CredentialVersion: "v1-" + id,
		ProviderOrder:     order,
		ConfigVersion:     1,
	}
}

// TestTransportPenaltyTLSLinkFailures 验证代理/链路 TLS 故障不再扣 Key 健康分，证书校验异常仍扣重故障。
func TestTransportPenaltyTLSLinkFailures(t *testing.T) {
	// 通过真实 TCP 连接发送 TLS fatal alert 原始字节，验证 Go http.Client 完整错误链归中性。
	for _, alertCode := range []byte{70, 20} { // 70=protocol_version, 20=bad_record_mac
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func(code byte) {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					buf := make([]byte, 4096)
					conn.SetReadDeadline(time.Now().Add(time.Second))
					_, _ = conn.Read(buf)
					_, _ = conn.Write([]byte{0x15, 0x03, 0x03, 0x00, 0x02, 0x02, code})
					time.Sleep(20 * time.Millisecond)
				}(c)
			}
		}(alertCode)
		req, _ := http.NewRequest("POST", "https://"+ln.Addr().String()+"/v1/messages", strings.NewReader("{}"))
		_, err = (&http.Client{Transport: GatewayTransport(nil)}).Do(req)
		ln.Close()
		if err == nil || transportPenalty(err) != Neutral {
			t.Fatalf("真实远端 TLS alert(code=%d) 应归中性: %v", alertCode, err)
		}
	}
	// RecordHeaderError 同样归中性。
	if got := transportPenalty(&net.OpError{Op: "remote error", Net: "tcp", Err: tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}}); got != Neutral {
		t.Fatalf("RecordHeaderError 应归中性: %v", got)
	}
	// 使用真实自签 TLS 服务器产生证书校验错误，验证安全异常不被豁免。
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer upstream.Close()
	tr := GatewayTransport(nil)
	defer tr.CloseIdleConnections()
	_, err := (&http.Client{Transport: tr}).Get(upstream.URL)
	if err == nil {
		t.Fatal("自签证书请求应失败")
	}
	if got := transportPenalty(err); got != Heavy {
		t.Fatalf("证书校验异常必须保留重故障: %v -> %v", err, got)
	}
}

// TestAnthropicEmptyBlockStartAllowsFailover 验证空 content_block_start 不锁定提交，紧随过载可切换备用 Key。
func TestAnthropicEmptyBlockStartAllowsFailover(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"))
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"备用回答\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer backup.Close()

	ex, hist := failoverBoundaryExecutor(t, []Candidate{failoverCandidate("p1", primary.URL, 0), failoverCandidate("p2", backup.URL, 1)})
	var out bytes.Buffer
	res, err := ex.Execute(context.Background(), ExecutionRequest{
		Request: Request{Model: "m", Protocol: "claude:messages"},
		Path:    "/v1/messages", Body: []byte(`{"model":"m"}`), Stream: true, RetrySafe: true,
	}, &out)
	if err != nil || !res.Result.Outcome.Success || res.Attempts != 2 || !strings.Contains(out.String(), "备用回答") {
		t.Fatalf("空块起始后过载应切到备用成功: attempts=%d err=%v out=%s", res.Attempts, err, out.String())
	}
	page, _ := hist.Query(context.Background(), records.Query{})
	detail, _ := hist.Get(context.Background(), page.Records[0].ID)
	if detail.State != "success" || len(detail.Attempts) != 2 {
		t.Fatalf("转移后逻辑记录状态不符: %+v", detail)
	}
}

// TestGeminiStreamPartialWithoutFinishReasonIsFailure 验证 Gemini 无 finishReason 断流判失败并扣健康分，不误报成功。
func TestGeminiStreamPartialWithoutFinishReasonIsFailure(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"半截\"}]}}]}\n\n"))
	}))
	defer primary.Close()

	ex, hist := failoverBoundaryExecutor(t, []Candidate{failoverCandidate("p1", primary.URL, 0)})
	var out bytes.Buffer
	res, err := ex.Execute(context.Background(), ExecutionRequest{
		Request: Request{Model: "m", Protocol: "gemini:generate_content"},
		Path:    "/v1beta/models/m:streamGenerateContent", Body: []byte(`{"model":"m"}`), Stream: true, RetrySafe: true,
	}, &out)
	if err == nil || res.Result.Outcome.Success {
		t.Fatalf("无 finishReason 断流不得返回成功: %+v err=%v", res, err)
	}
	page, _ := hist.Query(context.Background(), records.Query{})
	detail, _ := hist.Get(context.Background(), page.Records[0].ID)
	if detail.State != "failed" {
		t.Fatalf("断流记录应为 failed: %s", detail.State)
	}
}

// TestAnthropicCommitBoundaryOnToolAndText 验证空容器不提交、工具名与文字增量提交，以及 Gemini 非流式必须有 finishReason。
func TestAnthropicCommitBoundaryOnToolAndText(t *testing.T) {
	cases := []struct {
		name string
		ev   string
		want bool
	}{
		{"empty-text-start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, false},
		{"empty-tool-start-without-name", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","input":{}}}`, false},
		{"tool-start-with-name", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"Bash","input":{}}}`, true},
		{"empty-text-delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":""}}`, false},
		{"text-delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"a"}}`, true},
		{"input-json-delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":"}}`, true},
	}
	for _, tc := range cases {
		var s streamTerminal
		if got := s.observe("claude:messages", "", tc.ev); got != tc.want {
			t.Fatalf("%s: committed=%v want %v", tc.name, got, tc.want)
		}
	}
	if validJSONTerminal("gemini:generate_content", []byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)) {
		t.Fatal("Gemini 非流式缺 finishReason 不得判成功")
	}
	if !validJSONTerminal("gemini:generate_content", []byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)) {
		t.Fatal("Gemini 非流式带 finishReason 应判成功")
	}
}

// TestPreHeaderUnexpectedEOFAndHandshakeTimeout 验证响应头前 unexpected EOF/TLS 握手超时归中性，而响应头后流断仍归重故障。
func TestPreHeaderUnexpectedEOFAndHandshakeTimeout(t *testing.T) {
	if preHeaderTransportPenalty(io.ErrUnexpectedEOF) != Neutral || preHeaderTransportPenalty(errors.New("net/http: TLS handshake timeout")) != Neutral {
		t.Fatal("响应头前链路 EOF/握手超时应归中性")
	}
	if transportPenalty(io.ErrUnexpectedEOF) != Heavy {
		t.Fatal("响应流式正文后的断流仍应保留重故障")
	}
}

// TestRetryAdmissionKeepsUpstreamFailure 验证限流后同 Key 重试被冷却拒绝时，不覆盖真实上游错误。
func TestRetryAdmissionKeepsUpstreamFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()
	a := failoverCandidate("a", upstream.URL, 0)
	a.Provider.Request.Attempts = 2
	ex, _ := failoverBoundaryExecutor(t, []Candidate{a})
	req := ExecutionRequest{Request: Request{Model: "m", Protocol: "openai:chat"}, Path: "/v1/chat/completions", Body: []byte(`{"model":"m","messages":[]}`), RetrySafe: true}
	res, err := ex.Execute(t.Context(), req, io.Discard)
	if err == nil || err.Error() != "上游返回状态 429" || res.Attempts != 1 || res.Result.Status != 429 || res.Result.Outcome.RetryAfter != 30*time.Second {
		t.Fatalf("真实限流被本地拒绝覆盖: %+v %v", res, err)
	}
	res, err = ex.Execute(t.Context(), req, io.Discard)
	if !errors.Is(err, ErrNoCandidates) || res.Attempts != 0 || res.Result.Status != 503 || res.Result.Outcome.RetryAfter <= 0 || res.Result.Outcome.RetryAfter > 30*time.Second {
		t.Fatalf("纯冷却未返回 503: %+v %v", res, err)
	}
}
