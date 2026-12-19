package scheduling

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"
)

// 上传允许慢速持续推进，连续一分钟没有进展或整次发送超过二十分钟才中止。
const (
	uploadIdle  = time.Minute
	uploadLimit = 20 * time.Minute
)

// sendWatch 只控制一个请求，避免给复用的 HTTP/2 连接设置全局写期限。
type sendWatch struct {
	// mu 保护传输回调、超时回调与收到最终响应头时的交接。
	mu sync.Mutex
	// timer 为空表示已结束，deadline 为当前阶段的下次检查点，limit 为上传硬上限。
	timer           *time.Timer
	deadline, limit time.Time
	// phase 标记连接、上传或响应头等待，expired 保存触发取消的原因。
	phase, expired string
	// cancel 仅取消本次尝试。
	cancel context.CancelFunc
}

// armLocked 调整阶段期限。旧回调即使已启动，也会在锁内复查最新期限。
func (s *sendWatch) armLocked(phase string, d time.Duration) {
	if s.timer == nil || s.expired != "" {
		return
	}
	s.phase = phase
	s.deadline = time.Now().Add(d)
	s.timer.Reset(d)
}

// expire 仅在当前阶段真正到期时取消，进展只更新截止时间，不为每个数据块新建计时器。
func (s *sendWatch) expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer == nil || s.expired != "" {
		return
	}
	if remaining := time.Until(s.deadline); remaining > 0 {
		s.timer.Reset(remaining)
		return
	}
	s.expired = s.phase
	if s.phase == "send" && s.deadline.Equal(s.limit) {
		s.expired = "limit"
	}
	s.cancel()
}

// watchedBody 观察传输层对实际请求体的分块读取，不把诊断副本的读取算作发送进展。
type watchedBody struct {
	// ReadCloser 保留原始正文的关闭语义，watch 只属于本次尝试。
	io.ReadCloser
	watch *sendWatch
}

// Read 以传输层继续取数近似写入进展，最后一块仍须等 WroteRequest 确认。
func (b watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		s := b.watch
		s.mu.Lock()
		if s.phase == "send" && s.timer != nil && s.expired == "" {
			s.deadline = time.Now().Add(uploadIdle)
			if s.deadline.After(s.limit) {
				s.deadline = s.limit
			}
		}
		s.mu.Unlock()
	}
	return n, err
}

// doUpstream 在共享连接池上按单次请求配置响应头等待，保留已有总期限及调用方取消。
// first 为零时普通非流式请求只使用原总期限。
func doUpstream(client *http.Client, call *http.Request, first int, cancel context.CancelFunc) (*http.Response, error, string) {
	if first == 0 {
		resp, err := client.Do(call)
		return resp, err, ""
	}
	s := &sendWatch{cancel: cancel, phase: "connect", deadline: time.Now().Add(uploadIdle)}
	s.mu.Lock()
	s.timer = time.AfterFunc(uploadIdle, s.expire)
	s.mu.Unlock()
	if call.Body != nil && call.Body != http.NoBody {
		call.Body = watchedBody{call.Body, s}
		// Transport 换连接时会重新取得正文，继续观察重发进展，不改变可重试条件。
		if getBody := call.GetBody; getBody != nil {
			call.GetBody = func() (io.ReadCloser, error) {
				body, err := getBody()
				if err != nil {
					return nil, err
				}
				return watchedBody{body, s}, nil
			}
		}
	}
	trace := &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.limit = time.Now().Add(uploadLimit)
			s.armLocked("send", uploadIdle)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err != nil {
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.armLocked("wait", time.Duration(first)*time.Second)
		},
	}
	resp, err := client.Do(call.WithContext(httptrace.WithClientTrace(call.Context(), trace)))
	s.mu.Lock()
	s.timer.Stop()
	s.timer = nil
	expired := s.expired

	s.mu.Unlock()
	return resp, err, expired
}

// attemptTimeout 区分网关发送故障和响应慢。上传超时不扣供应商健康分，也不扩大可重试范围。
func attemptTimeout(result *AttemptResult, phase string, first int) error {
	result.Status = http.StatusGatewayTimeout
	result.Outcome.Penalty = Neutral
	switch phase {
	case "connect":
		return fmt.Errorf("获取上游连接超时（%s）", uploadIdle)
	case "send":
		return fmt.Errorf("上传请求停滞（%s 无发送进展）", uploadIdle)
	case "limit":
		return fmt.Errorf("上传请求超过总期限（%s）", uploadLimit)
	default:
		result.Outcome.Penalty = Light
		return fmt.Errorf("首次响应超时（%d 秒），未收到上游 HTTP 响应头", first)
	}
}
