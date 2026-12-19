package scheduling

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// silentConn 在请求已经到达后模拟链路静默丢包，服务端收不到后续探活帧。
type silentConn struct {
	// Conn 保留真实 TLS 连接的读取及关闭行为，drop 控制写入是否丢弃。
	net.Conn
	drop atomic.Bool
}

// Write 模拟已交给网络但未到达对端的数据。
func (c *silentConn) Write(p []byte) (int, error) {
	if c.drop.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// TestGatewayPingLoss 验证真实 HTTP/2 探活终止失效连接，后续请求可通过新连接完成。
func TestGatewayPingLoss(t *testing.T) {
	var link atomic.Pointer[silentConn]
	var count atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Error("未使用 HTTP/2")
		}
		if count.Add(1) == 1 {
			link.Load().drop.Store(true)
			<-r.Context().Done()
			return
		}
		w.WriteHeader(204)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	tr := GatewayTransport(nil)
	defer tr.CloseIdleConnections()
	tr.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	if tr.HTTP2.SendPingTimeout <= 0 || tr.HTTP2.PingTimeout <= 0 {
		t.Fatal("未启用探活")
	}
	tr.HTTP2.SendPingTimeout = 100 * time.Millisecond
	tr.HTTP2.PingTimeout = 200 * time.Millisecond
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		raw, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		c := &silentConn{Conn: raw}
		link.Store(c)
		return c, nil
	}
	client := http.Client{Transport: tr, Timeout: 4 * time.Second}
	resp, err := client.Post(server.URL, "text/plain", strings.NewReader("a"))
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "client connection lost") || transportPenalty(err) != Neutral {
		t.Fatalf("探活归因错误 %v", err)
	}
	resp, err = client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 || count.Load() != 2 {
		t.Fatalf("请求次数 %d，状态 %d", count.Load(), resp.StatusCode)
	}
}

// TestGatewayProxyFailure 验证代理拒绝建立隧道时不扣分，不泄露代理正文，仍保留原重试资格。
func TestGatewayProxyFailure(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" {
			t.Error("未建立隧道")
		}
		http.Error(w, "proxy-private", 502)
	}))
	defer proxy.Close()
	u, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	tr := GatewayTransport(u)
	defer tr.CloseIdleConnections()
	runner := HTTPRunner{Client: &http.Client{Transport: tr}}
	c := runtimeCandidate("a", 0, 0, nil)
	c.Provider.URL = "https://example.invalid"
	result, err := runner.Run(t.Context(), c, ExecutionRequest{Request: Request{Protocol: "openai:chat"}, Path: "/v1/chat/completions", Body: []byte("{}"), Stream: true}, "secret", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "502") || strings.Contains(err.Error(), "proxy-private") || result.Outcome.Penalty != Neutral || !result.Retryable {
		t.Fatalf("%+v %v", result, err)
	}
	if classifyHTTP(502, nil).Penalty != Heavy || classifyHTTP(407, nil).Penalty != Neutral || transportPenalty(errors.New("protocol error")) != Heavy || transportPenalty(&net.DNSError{Err: "offline"}) != Neutral {
		t.Fatal("代理、网络与上游故障未区分")
	}
}
