package scheduling

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestSlowUploadBudget 用真实 HTTP/2 流控让大请求写入超过首次响应期限，写完后立即答复。
func TestSlowUploadBudget(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Error("未使用 HTTP/2")
		}
		time.Sleep(1200 * time.Millisecond)
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil || n != r.ContentLength {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	runner := &HTTPRunner{Client: server.Client()}
	c := runtimeCandidate("a", 0, 0, nil)
	c.Provider.URL = server.URL
	c.Provider.Request.FirstByteSeconds = 1
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result, err := runner.Run(ctx, c, ExecutionRequest{Request: Request{Protocol: "openai:chat"}, Path: "/v1/chat/completions", Stream: true, Body: []byte(`{"stream":true,"input":"` + strings.Repeat("x", 8<<20) + `"}`)}, "secret", io.Discard)
	if err != nil || !result.Outcome.Success {
		t.Fatalf("慢上传后未成功: %+v %v", result, err)
	}
}

// stalledUpload 模拟传输层取得连接后停止取数，或每隔 40 秒继续取一个字节。
type stalledUpload bool

// RoundTrip 通过真实请求上下文等待网关取消，不接触外部服务。
func (progress stalledUpload) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	httptrace.ContextClientTrace(r.Context()).GotConn(httptrace.GotConnInfo{})
	for progress {
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(40 * time.Second):
			if _, err := r.Body.Read(make([]byte, 1)); err != nil {
				return nil, err
			}
		}
	}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// TestUploadLimits 使用虚拟时间验证无进展与持续慢传的不同期限，均不惩罚供应商。
func TestUploadLimits(t *testing.T) {
	for _, progress := range []stalledUpload{false, true} {
		synctest.Test(t, func(t *testing.T) {
			runner := &HTTPRunner{Client: &http.Client{Transport: progress}}
			c := runtimeCandidate("a", 0, 0, nil)
			c.Provider.URL = "https://example.invalid"
			start := time.Now()
			result, err := runner.Run(t.Context(), c, ExecutionRequest{Request: Request{Protocol: "openai:chat"}, Path: "/v1/chat/completions", Stream: true, Body: []byte(`{"stream":true,"input":"` + strings.Repeat("x", 100) + `"}`)}, "secret", io.Discard)
			want, reason := time.Minute, "上传请求停滞"
			if progress {
				want, reason = 20*time.Minute, "上传请求超过总期限"
			}
			if err == nil || !strings.Contains(err.Error(), reason) || result.Status != 504 || result.Outcome.Penalty != Neutral || time.Since(start) != want {
				t.Fatalf("耗时 %v，结果 %+v，错误 %v", time.Since(start), result, err)
			}
		})
	}
}

// TestCancelLargeStream 验证主动取消阻塞中的上传不关闭同一 HTTP/2 连接，也不扣健康分。
func TestCancelLargeStream(t *testing.T) {
	started := make(chan string, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	large, stop := context.WithCancel(ctx)
	defer stop()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > 1<<20 {
			started <- r.RemoteAddr
			<-r.Context().Done()
			return
		}
		io.Copy(io.Discard, r.Body)
		stop() // 小请求已经到达，在它返回之前取消同连接的大请求。
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		if r.ProtoMajor != 2 || r.RemoteAddr != <-started {
			t.Error("小请求未复用连接")
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	runner := &HTTPRunner{Client: server.Client()}
	c := runtimeCandidate("a", 0, 0, nil)
	c.Provider.URL = server.URL
	done := make(chan struct{})
	go func() {
		defer close(done)
		result, err := runner.Run(large, c, ExecutionRequest{Request: Request{Protocol: "openai:chat"}, Path: "/v1/chat/completions", Stream: true, Body: []byte(`{"stream":true,"input":"` + strings.Repeat("x", 8<<20) + `"}`)}, "secret", io.Discard)
		if !errors.Is(err, context.Canceled) || result.Outcome.Penalty != Neutral {
			t.Errorf("取消结果 %+v %v", result, err)
		}
	}()
	select {
	case addr := <-started:
		started <- addr
	case <-ctx.Done():
		t.Fatal("大请求未到达")
	}
	result, err := runner.Run(ctx, c, ExecutionRequest{Request: Request{Protocol: "openai:chat"}, Path: "/v1/chat/completions", Stream: true, Body: []byte(`{"stream":true}`)}, "secret", io.Discard)
	if err != nil || !result.Outcome.Success {
		t.Fatalf("并发请求失败 %+v %v", result, err)
	}
	<-done
}

// replayUpload 模拟传输层换连接后用 GetBody 重新发送正文。
type replayUpload struct{}

// RoundTrip 每隔四十秒读取一个字节，持续时间超过一次停滞期限。
func (replayUpload) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	trace := httptrace.ContextClientTrace(r.Context())
	trace.GotConn(httptrace.GotConnInfo{Reused: true})
	body, err := r.GetBody()
	if err != nil {
		return nil, err
	}
	defer body.Close()
	trace.GotConn(httptrace.GotConnInfo{})
	for range 2 {
		time.Sleep(40 * time.Second)
		if _, err = io.ReadFull(body, make([]byte, 1)); err != nil {
			return nil, err
		}
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
	}
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
}

// TestReplayUploadProgress 验证重发正文仍按实际取数刷新上传期限。
func TestReplayUploadProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid", strings.NewReader("ab"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err, phase := doUpstream(&http.Client{Transport: replayUpload{}}, req, 1, cancel)
		if err != nil {
			t.Fatalf("持续上传被中止，阶段 %s: %v", phase, err)
		}
		defer resp.Body.Close()
	})
}
