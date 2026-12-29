package scheduling

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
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

// transportPenalty 只将明确的网络或 TLS 链路传输故障记为中性，未知错误、证书校验异常与协议异常仍按重故障处理。
func transportPenalty(err error) Penalty {
	// 证书链、域名或有效期校验失败属于明确的安全异常，保留重故障，不按链路抖动豁免。
	var certVerify *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &certVerify) || errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &certInvalid) {
		return Heavy
	}
	// TLS 记录头非法、MAC 失败、版本不支持等 alert 常由代理隧道或中间链路截断改写产生，
	// 发生在上游 HTTP 状态与模型凭据校验之前，不能让具体 Key 承担重故障并被打入熔断。
	var recordHeader tls.RecordHeaderError
	if errors.As(err, &recordHeader) {
		return Neutral
	}
	var alertErr tls.AlertError
	if errors.As(err, &alertErr) {
		if certificateAlert(alertErr.Error()) {
			return Heavy
		}
		return Neutral
	}
	var op *net.OpError
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return Neutral
	}
	if errors.As(err, &op) {
		if op.Op == "dial" || op.Op == "proxyconnect" || op.Op == "read" || op.Op == "write" {
			return Neutral
		}
		// Go 将远端 TLS alert 包装为 net.OpError{Op:"remote error", Err:未导出 alert 类型}。
		if op.Op == "remote error" {
			if certificateAlert(op.Error()) {
				return Heavy
			}
			return Neutral
		}
	}
	// Go 的 HTTP/2 探活失败没有导出的错误类型，仅匹配底层完整错误，不能从响应正文推断。
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if cause.Error() == "http2: client connection lost" {
			return Neutral
		}
	}
	return Heavy
}

// preHeaderTransportPenalty 用于尚未收到上游 HTTP 响应头的连接失败分类。
// 在拿到响应头之前出现的 unexpected EOF 或 TLS 握手超时同样源于代理隧道断连或握手受阻，归中性；
// 但一旦进入响应正文流，流式断流仍按 transportPenalty 归重故障，避免掩盖上游输出中断。
func preHeaderTransportPenalty(err error) Penalty {
	if p := transportPenalty(err); p != Heavy {
		return p
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return Neutral
	}
	var errStr = err.Error()
	if strings.Contains(errStr, "net/http: TLS handshake timeout") {
		return Neutral
	}
	return Heavy
}

// certificateAlert 判断 TLS alert 文本是否明确指向证书拒绝，证书类 alert 仍按重故障计分。
func certificateAlert(message string) bool {
	for _, marker := range []string{
		"bad certificate", "unsupported certificate", "certificate revoked",
		"certificate expired", "unknown certificate", "certificate required",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
