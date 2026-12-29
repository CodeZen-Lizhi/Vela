package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/records"
	"github.com/CodeZen-Lizhi/vela/internal/scheduling"
)

// rejectBeforeSchedule 仅处理尚未交给执行器的业务拒绝；执行后的错误由 finishHTTP 随原会话结算。
func (s *Server) rejectBeforeSchedule(w http.ResponseWriter, r *http.Request, protocol string, body []byte, status int, code, message string) {
	if protocol != "" {
		if body == nil && (status == http.StatusUnauthorized || code == "invalid_action") && protocol != "gemini:files" {
			body = rejectedJSON(w, r)
		}
		s.recordRejection(r, protocol, body, message)
	}
	writeClientError(w, r, status, code, message)
}

// rejectedJSON 对尚未解析的请求只读取限时、限长的 JSON，拒绝时不解压、不读取上传文件。
func rejectedJSON(w http.ResponseWriter, r *http.Request) []byte {
	// limit 与记录正文上限一致，避免未认证请求占用正常业务的解压和读取预算。
	const limit = 1 << 20
	if r.Body == nil || r.ContentLength == 0 || r.ContentLength > limit || r.Header.Get("Content-Encoding") != "" || r.Header.Get("Expect") != "" || strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		return nil
	}
	controller := http.NewResponseController(w)
	if controller.SetReadDeadline(time.Now().Add(250*time.Millisecond)) != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	_ = controller.SetReadDeadline(time.Time{})
	if err != nil || len(data) > limit || !json.Valid(data) {
		return nil
	}
	return data
}

// recordRejection 复用调度器的记录库和隐私设置，不选路、不占用 Key；写入失败不改写原拒绝。
func (s *Server) recordRejection(r *http.Request, protocol string, body []byte, message string) {
	executor, ok := s.executor.(*scheduling.Executor)
	if !ok || executor.Records == nil {
		return
	}
	in := records.Input{Method: r.Method, Path: r.URL.Path, Headers: r.Header, Protocol: protocol, Type: protocolType(protocol), Body: body, Transport: "standard"}
	in.ModelID, in.Stream, _ = parseModelRequest(body)
	switch {
	case protocol == "openai:realtime":
		in.Type = "realtime"
		in.ModelID = r.URL.Query().Get("model")
	case isGeminiPath(r.URL.Path):
		in.ModelID, _, _ = strings.Cut(geminiModelPath(r.URL.Path), ":")
		in.Stream = strings.HasSuffix(r.URL.Path, ":streamGenerateContent")
	case protocol == "gemini:interactions" && in.ModelID == "":
		in.ModelID, _, in.Stream, _ = parseInteractionRequest(body)
	}
	if in.Stream {
		in.Transport = "stream"
	}
	if protocol == "openai:realtime" || protocol == "openai:responses" && r.Method == http.MethodGet {
		in.Transport = "websocket"
	}
	// 仅持久化有界调用名，避免正文中的超长字段进入搜索索引。
	if len(in.ModelID) > 4096 {
		in.ModelID = ""
	}
	if executor.Privacy != nil && in.Type == "chat" {
		cfg, engine := executor.Privacy.Snapshot()
		if cfg.Enabled {
			in.Scrub = engine.Begin("").Diagnostic()
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	token, _ := requestToken(r)
	if err := executor.Records.Reject(ctx, in, message, token, r.URL.Query().Get("key")); err != nil {
		log.Printf("保存网关拒绝记录失败: %T", err)
	}
}
