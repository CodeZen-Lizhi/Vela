package records

import (
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"
)

// networkTrace 只跟踪一次 RoundTrip，避免迟到的写入回调修改已经保存的记录。
type networkTrace struct {
	// mu 保护并发的连接与写入回调，以及返回响应时读取的时间点。
	mu sync.Mutex
	// started、connected、written 分别为开始传输、取得连接和成功写完请求的时刻。
	started, connected, written time.Time
}

// attach 在本地快照保存之后开始计时，与原有超时控制的 httptrace 回调叠加。
func (n *networkTrace) attach(req *http.Request) *http.Request {
	n.started = time.Now()
	trace := &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			n.mu.Lock()
			// 连接池在失效连接上透明重试时，重新等待实际写出。
			n.connected, n.written = time.Now(), time.Time{}
			n.mu.Unlock()
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				n.mu.Lock()
				n.written = time.Now()
				n.mu.Unlock()
			}
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

// snapshot 以 RoundTrip 返回为最终响应头边界，不让 1xx 提前结束等待。
// 上游提前拒绝时可能尚未写完，此时保留实际发送耗时，不猜测等待耗时。
func (n *networkTrace) snapshot(size int64, end time.Time) *NetworkTiming {
	n.mu.Lock()
	defer n.mu.Unlock()
	t := &NetworkTiming{RequestBytes: size, Phase: "connect"}
	t.ConnectMillis = new(end.Sub(n.started).Milliseconds())
	if n.connected.IsZero() || n.connected.After(end) {
		return t
	}
	t.ConnectMillis = new(n.connected.Sub(n.started).Milliseconds())
	t.Phase = "send"
	if n.written.IsZero() || n.written.After(end) {
		t.SendMillis = new(end.Sub(n.connected).Milliseconds())
		return t
	}
	t.SendMillis = new(n.written.Sub(n.connected).Milliseconds())
	t.Phase = "wait"
	t.WaitMillis = new(end.Sub(n.written).Milliseconds())
	return t
}
