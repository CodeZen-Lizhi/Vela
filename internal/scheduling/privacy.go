package scheduling

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/privacy"
)

// protectChat 在记录和选路之前替换正文，整轮重试和供应商切换共享同一份结果。
func (e *Executor) protectChat(req *ExecutionRequest) (*privacy.Turn, error) {
	if e.Privacy == nil || req.Type != "chat" {
		return nil, nil
	}
	c, engine := e.Privacy.Snapshot()
	if !c.Enabled {
		return nil, nil
	}
	started := time.Now()
	scope := ""
	if req.Request.Session != "" {
		digest := sha256.Sum256([]byte(req.Principal + "\x00" + req.Request.Session))
		scope = string(digest[:])
	}
	t := engine.Begin(scope)
	body, err := t.Request(req.Body)
	if err != nil {
		return nil, errors.New("隐私保护无法处理正文，未发送至上游")
	}
	req.Body = body
	req.Headers = req.Headers.Clone()
	for name, values := range req.Headers {
		switch http.CanonicalHeaderKey(name) {
		case "Session-Id", "Thread-Id", "Conversation_id", "Session_id", "Anthropic-Version", "Anthropic-Beta", "Openai-Beta", "Content-Type", "User-Agent":
			continue
		}
		for i, v := range values {
			values[i] = t.Mask(v)
		}
	}
	t.SetDuration(time.Since(started))
	if t.Summary().Blocked {
		return t, errors.New("隐私保护已拦截敏感内容，未发送至上游")
	}
	return t, nil
}
