package records

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestNetworkTiming 通过同一逻辑请求的两次真实 HTTP 尝试验证截断、迟到的最终响应头和首段正文分别计时。
func TestNetworkTiming(t *testing.T) {
	s, _ := fixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusEarlyHints)
		if r.URL.Path == "/fail" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			return
		}
		time.Sleep(30 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		time.Sleep(30 * time.Millisecond)
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	ctx, finish, err := s.Begin(context.Background(), Input{ModelID: "m1", Protocol: "openai:responses", Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			writes.Add(1)
		}
	}})
	client := &http.Client{Transport: &Transport{}}
	big := `{"input":"` + strings.Repeat("x", captureLimit+1) + `"}`
	for _, path := range []string{"/fail", "/ok"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL+path, strings.NewReader(big))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			if path != "/fail" {
				t.Fatal(err)
			}
			continue
		}
		_, readErr := io.Copy(io.Discard, resp.Body)
		if closeErr := resp.Body.Close(); readErr != nil || closeErr != nil || path != "/ok" {
			t.Fatalf("响应结果异常 %s: %v %v", path, readErr, closeErr)
		}
	}
	if err := finish(nil); err != nil {
		t.Fatal(err)
	}
	page, err := s.Query(context.Background(), Query{})
	if err != nil || len(page.Records) != 1 {
		t.Fatalf("查询记录失败: %v", err)
	}
	detail, err := s.Get(context.Background(), page.Records[0].ID)
	if err != nil || len(detail.Attempts) != 2 || writes.Load() != 2 {
		t.Fatalf("尝试或外层跟踪缺失: %v, 写入次数 %d", err, writes.Load())
	}
	for _, attempt := range detail.Attempts {
		n := attempt.Network
		if n == nil || n.RequestBytes != int64(len(big)) || n.ConnectMillis == nil || n.SendMillis == nil || n.WaitMillis == nil {
			t.Fatalf("网络计时或请求大小缺失: %+v", n)
		}
	}
	failed, ok := detail.Attempts[0].Network, detail.Attempts[1].Network
	if failed.Phase != "wait" || failed.BodyMillis != nil || detail.Attempts[0].FirstByteMillis != nil {
		t.Fatalf("信息性响应被误计为最终响应: %+v", failed)
	}
	if ok.Phase != "done" || *ok.WaitMillis < 20 || ok.BodyMillis == nil || *ok.BodyMillis < 20 || detail.FirstByteMillis == nil || *detail.FirstByteMillis < *ok.WaitMillis+*ok.BodyMillis {
		t.Fatalf("完整响应头和正文未独立计时: %+v", ok)
	}
}

// TestNetworkInterruptedUpload 让 HTTP/2 上游不读取大请求，确认主动取消时停在上传阶段且没有伪造等待时间。
func TestNetworkInterruptedUpload(t *testing.T) {
	s, _ := fixture(t)
	ctx, finish, err := s.Begin(t.Context(), Input{ModelID: "m1", Protocol: "openai:responses", Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	defer upstream.Close()
	client := upstream.Client()
	client.Transport = &Transport{Base: client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, strings.NewReader(strings.Repeat("x", 8<<20)))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("上传未被取消")
	}
	if ctx.Err() != context.Canceled {
		t.Fatalf("请求未到达测试上游: %v", err)
	}
	if err := finish(err); err != nil {
		t.Fatal(err)
	}
	page, err := s.Query(t.Context(), Query{})
	if err != nil || len(page.Records) != 1 {
		t.Fatalf("查询记录失败: %v", err)
	}
	detail, err := s.Get(t.Context(), page.Records[0].ID)
	if err != nil || len(detail.Attempts) != 1 {
		t.Fatalf("上传未保存: %v", err)
	}
	n := detail.Attempts[0].Network
	if n == nil || n.Phase != "send" || n.RequestBytes != req.ContentLength || n.SendMillis == nil || n.WaitMillis != nil || n.BodyMillis != nil {
		t.Fatalf("上传中断错误归因: %+v", n)
	}
}
