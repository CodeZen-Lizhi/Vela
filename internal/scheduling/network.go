package scheduling

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/outbound"
)

// GatewayTransport 为网关直连与代理连接池启用 HTTP/2 探活，保留默认空闲回收及调用方关闭职责。
func GatewayTransport(proxy *url.URL) *http.Transport {
	tr := outbound.Transport(proxy)
	// 没有收到帧才探测。PING 不进入响应正文，也不刷新业务空闲期限。
	tr.HTTP2 = &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 10 * time.Second}
	if proxy != nil {
		tr.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
			if resp.StatusCode != http.StatusOK {
				// CONNECT 失败时标准库仅返回状态文字。保留代理归属，避免转发代理自定义原因中的敏感数据。
				return &net.OpError{Op: "proxyconnect", Net: "tcp", Err: fmt.Errorf("代理隧道建立失败（HTTP %d）", resp.StatusCode)}
			}
			return nil
		}
	}
	return tr
}

// transportPenalty 只将明确的网络故障记为中性，未知错误、上游证书与协议异常仍按重故障处理。
func transportPenalty(err error) Penalty {
	var op *net.OpError
	var dns *net.DNSError
	if errors.As(err, &dns) || errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect" || op.Op == "read" || op.Op == "write") {
		return Neutral
	}
	// Go 的 HTTP/2 探活失败没有导出的错误类型，仅匹配底层完整错误，不能从响应正文推断。
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if cause.Error() == "http2: client connection lost" {
			return Neutral
		}
	}
	return Heavy
}
