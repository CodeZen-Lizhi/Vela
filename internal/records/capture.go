package records

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// captureLimit 是单个正文快照的上限，不限制真实转发的响应大小。
const captureLimit = 1 << 20

// httpSSEEventLimit 与 HTTP runner 的 128 MiB 事件边界一致，用量观察不受正文快照上限限制。
const httpSSEEventLimit = 128 << 20

// omittedResponseBody 说明非文本媒体只保留状态和响应头，不保存任意媒体字节。
const omittedResponseBody = "[非文本响应：仅保存元信息]"

// textResponse 按真实 Content-Type 判断可保存文本；空头沿用旧 JSON/SSE 适配器的兼容行为。
func textResponse(contentType string) bool {
	if contentType == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") || mediaType == "application/xml" || strings.HasSuffix(mediaType, "+xml")
}

// LocalError 标识实际出站前的本地采集错误，调用方不得将其计为上游健康故障或重试。
type LocalError struct {
	// Cause 是保留给本机诊断的原始错误，对外只返回稳定说明。
	Cause error
}

// Error 返回无凭据和数据库细节的本地错误说明。
func (e *LocalError) Error() string { return "本地请求记录准备失败" }

// Unwrap 保留本机错误链用于定位。
func (e *LocalError) Unwrap() error { return e.Cause }

// Transport 在真实出站位置旁路记录，未关联逻辑请求时原样转发。
type Transport struct {
	// Base 为项目已有代理与 TLS 传输；不改变认证、重试或重定向规则。
	Base http.RoundTripper
}

// RoundTrip 对已知长度的 HTTP 请求分阶段计时，仍只观察调用方实际读取的响应。
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if !HasSession(req.Context()) {
		return base.RoundTrip(req)
	}
	var trace *networkTrace
	if req.ContentLength > 0 || req.Body == nil || req.Body == http.NoBody {
		trace = &networkTrace{}
	}
	finish, err := prepareStreamCapture(req, false, trace)
	if err != nil {
		return nil, err
	}
	if trace != nil {
		req = trace.attach(req)
	}
	response, err := base.RoundTrip(req)
	return finish(response, err)
}

// PrepareStreamCapture 在真实出站前登记尝试，从完整正文副本提取模型和处理档位，再旁路读取响应；WebSocket 复用脱敏、用量和费用结算。
// forceStream 允许 WebSocket 事件以内部 SSE 形状采集，握手状态仍保留为真实的 101。
func PrepareStreamCapture(req *http.Request, forceStream bool) (func(*http.Response, error) (*http.Response, error), error) {
	return prepareStreamCapture(req, forceStream, nil)
}

// prepareStreamCapture 复用尝试登记和响应包装，只有 HTTP 传输提供网络阶段跟踪。
func prepareStreamCapture(req *http.Request, forceStream bool, trace *networkTrace) (func(*http.Response, error) (*http.Response, error), error) {
	run, _ := req.Context().Value(sessionKey{}).(*session)
	if run == nil {
		return func(response *http.Response, err error) (*http.Response, error) { return response, err }, nil
	}
	target, _ := req.Context().Value(targetKey{}).(Target)
	secrets := headerSecrets(req.Header)
	var requestBody []byte
	var upstreamModel *string
	upstreamTier := requestTier(nil, req.Header, run.record.Protocol)
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, &LocalError{Cause: err}
		}
		requestBody, err = io.ReadAll(io.LimitReader(body, captureLimit+1))
		if err == nil {
			var metadata struct {
				// Model 只取实际出站正文中的顶层模型，不将大段输入保留为元数据。
				Model *string `json:"model"`
				// ServiceTier 从完整正文提取，避免诊断快照截断造成 Fast 漏记；非字符串值交由识别器忽略。
				ServiceTier any `json:"service_tier"`
			}
			// 快照截断不能影响模型身份与处理档位；解析副本的完整 JSON，不读取或改写实际转发流。
			// 非 JSON 或无效 model 沿用未知及 URL 提取规则，不阻断原有转发。
			if json.NewDecoder(io.MultiReader(bytes.NewReader(requestBody), body)).Decode(&metadata) == nil {
				upstreamModel = metadata.Model
				upstreamTier = requestTier(metadata.ServiceTier, req.Header, run.record.Protocol)
			}
		}
		body.Close()
		if err != nil {
			return nil, &LocalError{Cause: err}
		}
	}
	started := time.Now()
	a := Attempt{Polling: strings.TrimPrefix(run.record.Protocol, "openai:") == "video" && req.Method == http.MethodGet, Target: target, Path: req.URL.EscapedPath(), StartedAt: started.UnixMilli(), Charges: []Charge{}}
	if run.record.Type == "image" {
		a.ImageProgress = &ImageProgress{Phase: "connecting"}
	}
	payload := Payload{RequestHeaders: safeHeaders(req.Header), RequestBody: sanitize(string(requestBody), secrets), BodyState: "available"}
	if len(requestBody) > captureLimit {
		payload.BodyState = "truncated"
	}
	if !strings.Contains(strings.ToLower(req.Header.Get("Content-Type")), "json") && len(requestBody) > 0 {
		payload.RequestBody = "[非文本请求：仅保存元信息]"
	}
	if run.record.Protocol == "openai:realtime" {
		payload.BodyState = "unavailable"
	}
	run.mu.Lock()
	run.secrets = append(run.secrets, secrets...)
	a.Number = len(run.record.Attempts) + 1
	run.record.Target = target
	run.record.Attempts = append(run.record.Attempts, a)
	var model map[string]any
	_ = json.Unmarshal(requestBody, &model)
	if run.record.Source != "business" {
		run.record.Effort, _ = model["reasoning_effort"].(string)
		if run.record.Effort == "" {
			run.record.Effort, _ = object(model["reasoning"])["effort"].(string)
		}
		run.record.Tier = upstreamTier
	}
	if upstreamModel != nil {
		run.record.UpstreamModel = *upstreamModel
	}
	if run.record.UpstreamModel == "" && strings.Contains(req.URL.Path, "/models/") {
		part := strings.SplitN(req.URL.Path, "/models/", 2)[1]
		run.record.UpstreamModel = strings.SplitN(part, ":", 2)[0]
	}
	// Realtime 的实际模型来自 GET 握手查询串；只提取 model，不保留其他查询参数。
	if run.record.Protocol == "openai:realtime" {
		run.record.UpstreamModel = req.URL.Query().Get("model")
	}
	if spec, ok := model["size"].(string); ok {
		run.mediaSpecification = spec
	}
	if spec, ok := model["resolution"].(string); ok {
		run.mediaSpecification = spec
	}
	if quality, ok := model["quality"].(string); ok {
		run.mediaQuality = quality
	}
	specification, quality := run.mediaSpecification, run.mediaQuality
	// 出站前登记本地尝试必须有有限等待；数据库被清理等事务占用超时时按本地错误中止，
	// 不脱离客户端取消无限期占用数据库连接或熔断恢复试探名额。
	saveCtx, cancelSave := context.WithTimeout(context.WithoutCancel(req.Context()), 3*time.Second)
	saveErr := run.store.save(saveCtx, run.record, false)
	cancelSave()
	if saveErr != nil {
		run.record.Attempts = run.record.Attempts[:len(run.record.Attempts)-1]
	} else if scope, _ := req.Context().Value(attemptKey{}).(*attemptScope); scope != nil {
		scope.number = a.Number
	}
	run.mu.Unlock()
	if saveErr != nil {
		return nil, &LocalError{Cause: saveErr}
	}
	if a.ImageProgress != nil {
		progress := *a.ImageProgress
		a.ImageProgress = &progress
	}
	b := &captureBody{run: run, attempt: a, payload: payload, started: started, secrets: secrets, specification: specification, quality: quality, stream: forceStream}
	if forceStream {
		b.eventLimit = 16*1024*1024 + 16
	}
	if spec, ok := model["size"].(string); ok {
		b.specification = spec
	}
	if b.specification == "" {
		b.specification, _ = model["resolution"].(string)
	}
	if quality, ok := model["quality"].(string); ok {
		b.quality = quality
	}
	return func(resp *http.Response, err error) (*http.Response, error) {
		if trace != nil {
			end := time.Now()
			b.attempt.Network = trace.snapshot(req.ContentLength, end)
			if err == nil {
				b.headersAt = end
				b.attempt.Network.Phase = "body"
			}
		}
		if err != nil {
			b.attempt.Error = "上游连接失败"
			b.complete()
			return nil, err
		}
		b.stream = b.stream || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
		b.omitBody = !textResponse(resp.Header.Get("Content-Type"))
		run.mu.Lock()
		run.binaryResponse = b.omitBody
		run.mu.Unlock()
		b.ReadCloser = resp.Body
		b.attempt.Status = resp.StatusCode
		b.payload.ResponseHeaders = run.clean(sanitize(safeHeaders(resp.Header), secrets))
		resp.Body = b
		return resp, nil
	}, nil
}

// CloseIdleConnections 将连接池释放传递到原有传输。
func (t *Transport) CloseIdleConnections() {
	if closer, ok := t.Base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// captureBody 旁路收集有界正文并逐个 SSE 事件提取用量，不积累整个长流。
type captureBody struct {
	io.ReadCloser
	// run 与 attempt 关联逻辑请求；once 保证响应关闭或 EOF 只结算一次。
	run     *session
	attempt Attempt
	payload Payload
	once    sync.Once
	started time.Time
	// headersAt 为 HTTP 最终响应头返回时间，握手和未采集的传输保持零值。
	headersAt time.Time
	secrets   []string
	// raw 保存有界快照；jsonBody 临时保存非流式实际已读正文，关闭后释放，不受快照限制。
	raw      bytes.Buffer
	jsonBody bytes.Buffer
	// pending 与 event 分别保存未完成行和事件；超限后丢弃到对应边界，避免误解析残片。
	pending []byte
	event   bytes.Buffer
	// eventType 保留 SSE event 行，仅用于无 JSON type 的图片进度事件。
	eventType    string
	lineDropped  bool
	eventDropped bool
	// responseIDs 仅用于 Realtime，去重同一连接已经结算的 response.done 快照。
	responseIDs map[string]struct{}
	// eventLimit 只约束用量观察的单事件缓冲；零使用 HTTP 的 128 MiB，WebSocket 为 16 MiB。
	eventLimit int
	usage      *Usage
	stream     bool
	// omitBody 为真实非文本响应，既不积累完整 JSON，也不保存媒体字节快照。
	omitBody bool
	// specification、quality 来自该次真实请求，不从当前模型配置猜测媒体规格。
	specification string
	quality       string
	truncated     bool
	readErr       error
	// lastProgressSave 限制图片活动快照最多每秒写入一次，终态不受此限制。
	lastProgressSave time.Time
}

// Read 转发所有实际字节，首字按第一次非空正文计时；EOF 不替代上层协议终态判断。
func (b *captureBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.observeFirstByte()
		// Realtime 的音频和转写只在观察器瞬时解析，不进入通用正文快照。
		if !b.omitBody && b.run.record.Protocol != "openai:realtime" {
			room := captureLimit - b.raw.Len()
			if room > 0 {
				b.raw.Write(p[:min(n, room)])
			}
			if n > room {
				b.truncated = true
			}
		}
		if b.stream && !b.omitBody && !b.run.resourceQuery {
			b.pending = append(b.pending, p[:n]...)
			for {
				line, rest, ok := bytes.Cut(b.pending, []byte("\n"))
				if !ok {
					break
				}
				b.accept(line)
				b.pending = rest
			}
			limit := b.eventLimit
			if limit == 0 {
				limit = httpSSEEventLimit
			}
			if len(b.pending) > limit {
				b.pending = nil
				b.lineDropped = true
				b.eventDropped = true
			}
		} else if !b.omitBody && !b.run.resourceQuery {
			b.jsonBody.Write(p[:n])
		}
	}
	if err != nil && err != io.EOF {
		b.readErr = err
		b.attempt.Error = "读取上游响应中断"
	}
	return n, err
}

// observeFirstByte 记录单次尝试首次收到正文的耗时；仅未失败的成功响应直接写入逻辑记录首字，失败尝试由交付出口确认后再计入。
func (b *captureBody) observeFirstByte() {
	if b.attempt.FirstByteMillis != nil {
		return
	}
	now := time.Now()
	ms := now.Sub(b.started).Milliseconds()
	if !b.headersAt.IsZero() {
		b.attempt.Network.BodyMillis = new(now.Sub(b.headersAt).Milliseconds())
		b.attempt.Network.Phase = "done"
	}
	b.attempt.FirstByteMillis = &ms
	b.run.mu.Lock()
	defer b.run.mu.Unlock()
	if b.attempt.Number >= 1 && b.attempt.Number <= len(b.run.record.Attempts) {
		b.run.record.Attempts[b.attempt.Number-1].FirstByteMillis = &ms
		b.run.record.Attempts[b.attempt.Number-1].Status = b.attempt.Status
	}
	if b.run.record.FirstByteMillis == nil && (b.attempt.Status >= 200 && b.attempt.Status < 300 || b.attempt.Status == 101) {
		total := b.started.UnixMilli() - b.run.record.StartedAt + ms
		b.run.record.FirstByteMillis = &total
	}
}

// accept 按 SSE 空行划分事件，多条 data 行以换行合并；超限事件只丢弃用量观察。
func (b *captureBody) accept(line []byte) {
	if b.lineDropped {
		b.lineDropped = false
		return
	}
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		b.acceptEvent()
		return
	}
	if kind, ok := bytes.CutPrefix(line, []byte("event:")); ok {
		b.eventType = strings.TrimSpace(string(kind))
	}
	if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
		data = bytes.TrimPrefix(data, []byte(" "))
		limit := b.eventLimit
		if limit == 0 {
			limit = httpSSEEventLimit
		}
		if b.eventDropped || b.event.Len()+len(data)+1 > limit {
			b.eventDropped = true
			b.event.Reset()
			return
		}
		b.event.Write(data)
		b.event.WriteByte('\n')
	}
}

// acceptEvent 在完整 SSE 边界观察图片进度并合并累计用量；结束后清除事件状态。
func (b *captureBody) acceptEvent() {
	if !b.eventDropped {
		b.observeImageProgress(b.event.Bytes())
		b.observeUsage(b.event.Bytes())
	}
	b.event.Reset()
	b.eventType = ""
	b.eventDropped = false
}

// observeImageProgress 复用完整 SSE 事件边界提取图片阶段、帧数和预览数，不保留媒体内容。
func (b *captureBody) observeImageProgress(data []byte) {
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	var event struct {
		// Type 为上游事件类型，保存前脱敏并限制长度。
		Type string `json:"type"`
	}
	_ = json.Unmarshal(data, &event)
	if event.Type == "" {
		event.Type = b.eventType
	}
	imageEvent := strings.Contains(event.Type, "image_generation") || strings.HasPrefix(event.Type, "image_edit.")
	if b.attempt.ImageProgress == nil && !imageEvent {
		return
	}
	if b.attempt.ImageProgress == nil {
		b.attempt.ImageProgress = &ImageProgress{}
	}
	progress := b.attempt.ImageProgress
	progress.Phase = "streaming"
	progress.Frames++
	progress.LastEvent = sanitize(event.Type, b.secrets)
	if len(progress.LastEvent) > 256 {
		progress.LastEvent = progress.LastEvent[:256]
	}
	progress.LastEventAt = time.Now().UnixMilli()
	if strings.HasSuffix(event.Type, ".partial_image") {
		progress.PartialImages++
	}
	if time.Since(b.lastProgressSave) < time.Second {
		return
	}
	b.lastProgressSave = time.Now()
	b.run.mu.Lock()
	defer b.run.mu.Unlock()
	snapshot := *progress
	a := &b.run.record.Attempts[b.attempt.Number-1]
	a.ImageProgress, a.Status, a.FirstByteMillis = &snapshot, b.attempt.Status, b.attempt.FirstByteMillis
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.run.writeErr = errors.Join(b.run.writeErr, b.run.store.save(ctx, b.run.record, false))
}

// observeUsage 普通流合并累计快照；Realtime 按独立 response.id 累加，重复终态不重复计费。
func (b *captureBody) observeUsage(data []byte) {
	if b.run.record.Protocol != "openai:realtime" {
		u := parseUsage(data, b.run.record.Protocol)
		// Anthropic message_start 的 output_tokens=1 是流起始占位值，并非实际输出；
		// 标记输出未知，后续 message_delta 合并补齐，若中途断流则不会被当作完整用量混入逻辑总账。
		if u != nil && isAnthropicStartEvent(data, b.run.record.Protocol) {
			u.outputKnown = false
		}
		if u != nil {
			b.usage = mergeUsage(b.usage, u)
		}
		return
	}
	var event struct {
		// Type 与 Response.ID 是 Realtime 终态和去重身份，不从增量事件推测费用。
		Type     string `json:"type"`
		Response struct {
			ID string `json:"id"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &event) != nil || event.Type != "response.done" || event.Response.ID == "" {
		return
	}
	if _, seen := b.responseIDs[event.Response.ID]; seen {
		return
	}
	u := parseUsage(data, b.run.record.Protocol)
	if u == nil {
		return
	}
	if b.responseIDs == nil {
		b.responseIDs = make(map[string]struct{})
	}
	b.responseIDs[event.Response.ID] = struct{}{}
	if b.usage == nil {
		b.usage = u
		return
	}
	b.usage.inputKnown = b.usage.inputKnown && u.inputKnown
	b.usage.outputKnown = b.usage.outputKnown && u.outputKnown
	addUsage(b.usage, u)
}

// isAnthropicStartEvent 判断流事件是否为 Anthropic message_start 前奏事件。
func isAnthropicStartEvent(data []byte, protocol string) bool {
	p := strings.TrimPrefix(protocol, "openai:")
	if p != "anthropic" && p != "claude:messages" {
		return false
	}
	var event struct {
		// Type 为 Anthropic 原生事件类型。
		Type string `json:"type"`
	}
	return json.Unmarshal(data, &event) == nil && event.Type == "message_start"
}

// Close 先关闭原响应，再持久化已观察内容；调用者未读完时不继续主动读取。
func (b *captureBody) Close() error { err := b.ReadCloser.Close(); b.complete(); return err }

// complete 固定一次真实尝试的内容与费用，写入错误交给逻辑收尾统一传播。
func (b *captureBody) complete() {
	b.once.Do(func() {
		if !b.headersAt.IsZero() && b.attempt.FirstByteMillis == nil {
			b.attempt.Network.BodyMillis = new(time.Since(b.headersAt).Milliseconds())
		}
		if b.run.resourceQuery {
			b.usage = &Usage{inputKnown: true, outputKnown: true}
		} else if b.stream {
			b.accept(b.pending)
			b.acceptEvent()
		} else {
			b.usage = parseUsage(b.jsonBody.Bytes(), b.run.record.Protocol)
		}
		if !b.run.resourceQuery && strings.TrimPrefix(b.run.record.Protocol, "openai:") == "video" {
			var status map[string]any
			if json.Unmarshal(b.jsonBody.Bytes(), &status) == nil {
				b.attempt.BillingPending = status["status"] == "queued" || status["status"] == "in_progress"
			}
		}
		b.jsonBody = bytes.Buffer{}
		if b.usage != nil {
			if b.usage.Unit == "" && (!b.usage.inputKnown || !b.usage.outputKnown) {
				b.usage = nil
			} else {
				if b.specification != "" {
					b.usage.Specification = b.specification
				}
				b.usage.Quality = b.quality
			}
		}
		b.attempt.EndedAt = time.Now().UnixMilli()
		b.attempt.DurationMillis = time.Since(b.started).Milliseconds()
		if b.attempt.Status >= 400 && b.attempt.Error == "" {
			b.attempt.Error = http.StatusText(b.attempt.Status)
		}
		b.payload.ResponseBody = b.run.clean(sanitize(b.raw.String(), b.secrets))
		if b.attempt.Status >= 400 {
			b.attempt.Error = upstreamErrorSummary(b.attempt.Error, b.payload.ResponseBody)
		}

		if b.omitBody {
			b.payload.ResponseBody = omittedResponseBody
			b.payload.BodyState = "unavailable"
		}
		if b.truncated {
			b.payload.BodyState = "truncated"
		}
		b.run.mu.Lock()
		defer b.run.mu.Unlock()
		r := &b.run.record
		b.attempt.Usage = b.usage
		if b.run.resourceQuery {
			zero := 0.0
			b.attempt.Cost, b.attempt.Charges = &zero, []Charge{}
		} else {
			b.attempt.Cost, b.attempt.Charges = estimate(r.Pricing, b.usage, b.attempt.Multiplier, r.Tier, time.UnixMilli(r.StartedAt))
		}
		r.Attempts[b.attempt.Number-1] = b.attempt
		b.run.reconcileSettlement()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := b.run.saveWithPayload(ctx, b.attempt.Number, b.payload); err != nil {
			b.run.writeErr = errors.Join(b.run.writeErr, err)
		}
	})
}

// reconcileSettlement 按当前尝试事实重算逻辑记录的总用量、总费用、未知费用计数与首字。
// 仅交付或成功响应的尝试计入逻辑总账；前序未交付失败仍保留在 Attempt 与 Key 维度统计中。
// 调用方必须已持有 s.mu；交付/成功尝试缺完整用量或价格时 r.Usage/r.Cost 保持 nil。
func (s *session) reconcileSettlement() {
	r := &s.record
	var total *Usage
	cost := 0.0
	charges := []Charge{}
	unknownCosts := 0
	billable := 0
	complete := true
	var deliveredFirstByte *int64
	for i := range r.Attempts {
		a := &r.Attempts[i]
		if s.deliveredAttempt != 0 && s.deliveredAttempt == a.Number {
			if a.FirstByteMillis != nil {
				ms := a.StartedAt - r.StartedAt + *a.FirstByteMillis
				deliveredFirstByte = &ms
			}
		}
		relevant := logicalAttemptIncluded(r.Protocol, s.deliveredAttempt, *a)
		if relevant && a.Usage != nil {
			if total == nil {
				total = &Usage{}
			}
			addUsage(total, a.Usage)
			billable++
		} else if !a.BillingPending && relevant {
			complete = false
		}
		if a.BillingPending && a.Cost == nil {
			continue
		}
		if relevant && a.Cost != nil {
			cost += *a.Cost
			charges = append(charges, a.Charges...)
			billable++
		} else if relevant && a.Cost == nil {
			// 有真实用量但缺价格/倍率时同样不能按部分费用冒充完整费用。
			unknownCosts++
		}
	}
	if !complete {
		r.Usage = nil
	} else {
		r.Usage = total
	}
	r.UnknownCosts = unknownCosts
	if unknownCosts > 0 || !complete || billable == 0 {
		r.Cost = nil
		r.Charges = []Charge{}
	} else {
		r.Cost = &cost
		r.Charges = charges
	}
	if s.deliveredAttempt != 0 {
		r.FirstByteMillis = deliveredFirstByte
	}
}

// sensitiveKey 标识不可保存或复制的认证字段，不清除正常 token 用量字段。
func sensitiveKey(name string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	switch name {
	case "authorization", "proxy_authorization", "cookie", "set_cookie", "x_api_key", "api_key", "apikey", "x_goog_api_key", "access_token", "refresh_token", "secret", "password", "b64_json", "base64":
		return true
	}
	return false
}

// headerSecrets 提取本次使用凭据，覆盖响应中回显的原文与 URL 编码。
func headerSecrets(h http.Header) []string {
	result := []string{}
	for key, values := range h {
		if sensitiveKey(key) {
			for _, v := range values {
				result = append(result, v)
				if strings.HasPrefix(v, "Bearer ") {
					result = append(result, strings.TrimPrefix(v, "Bearer "))
				}
			}
		}
	}
	return result
}

// safeHeaders 将认证头统一脱敏；普通头也检查已知认证值的回显。
func safeHeaders(h http.Header) string {
	if h == nil {
		return "{}"
	}
	copy := h.Clone()
	secrets := headerSecrets(h)
	for key, values := range copy {
		if sensitiveKey(key) {
			copy[key] = []string{"[REDACTED]"}
		} else {
			for i, value := range values {
				copy[key][i] = sanitize(value, secrets)
			}
		}
	}
	data, _ := json.Marshal(copy)
	return string(data)
}

// redact 删除凭据及其 URL 转义形式，空凭据不参与替换。
func redact(text, secret string) string {
	if secret == "" {
		return text
	}
	encoded, _ := json.Marshal(secret)
	escaped := string(encoded[1 : len(encoded)-1])
	for _, s := range []string{secret, escaped, strings.ReplaceAll(escaped, "/", string([]byte{92, 47})), url.QueryEscape(secret), url.PathEscape(secret)} {
		text = strings.ReplaceAll(text, s, "[REDACTED]")
	}
	return text
}

// sanitize 对 JSON 递归移除认证及媒体二进制，SSE 按完整事件合并 data 后清理；截断只影响快照。
func sanitize(text string, secrets []string) string {
	for _, secret := range secrets {
		text = redact(text, secret)
	}
	var value any
	parsed := false
	if json.Unmarshal([]byte(text), &value) == nil {
		parsed = true
		scrub(value)
		data, _ := json.Marshal(value)
		text = string(data)
	} else if strings.Contains(text, "data:") {
		text = sanitizeSSE(text)
		parsed = true
	}
	// 未完成 JSON 或纯文本不得保留内嵌媒体；无法安全解析时只留元信息提示。
	if !parsed && containsEmbeddedMedia(text) {
		return "[包含内嵌媒体：未保存正文，仅保留元信息]"
	}
	if len(text) > captureLimit {
		text = text[:captureLimit] + "\n[正文已截断]"
	}
	return strings.ToValidUTF8(text, "�")
}

// sanitizeSSE 只改写诊断快照，按事件合并多行 JSON；含媒体的残缺事件仅留元信息，其他文本事件原样保留。
func sanitizeSSE(text string) string {
	events := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n")
	for i, event := range events {
		lines := strings.Split(event, "\n")
		var fragments []string
		for _, line := range lines {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				fragments = append(fragments, strings.TrimPrefix(data, " "))
			}
		}
		if len(fragments) == 0 {
			continue
		}
		raw := strings.Join(fragments, "\n")
		var value any
		var saved string
		if json.Unmarshal([]byte(raw), &value) == nil {
			scrub(value)
			data, _ := json.Marshal(value)
			saved = string(data)
		} else if containsEmbeddedMedia(event) {
			saved = "[包含内嵌媒体：未保存正文，仅保留元信息]"
		} else {
			continue
		}
		result := make([]string, 0, len(lines))
		written := false
		for _, line := range lines {
			if strings.HasPrefix(line, "data:") {
				if !written {
					result = append(result, "data: "+saved)
					written = true
				}
			} else {
				result = append(result, line)
			}
		}
		events[i] = strings.Join(result, "\n")
	}
	return strings.Join(events, "\n\n")
}

// containsEmbeddedMedia 识别无法安全解析的快照中的媒体字段，覆盖 audio.data 及音频增量事件。
func containsEmbeddedMedia(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, ";base64,") || strings.Contains(lower, `"b64_json"`) || strings.Contains(lower, `"base64"`) ||
		(strings.Contains(lower, `"audio"`) || strings.Contains(lower, ".audio.")) && (strings.Contains(lower, `"data"`) || strings.Contains(lower, `"delta"`))
}

// scrub 在原数据结构内去除认证和完整媒体，保留其他文本及规格。
func scrub(value any) {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if sensitiveKey(key) || key == "data" && isEncodedMedia(item) {
				v[key] = "[REDACTED]"
			} else if s, ok := item.(string); ok && strings.Contains(strings.ToLower(s), ";base64,") {
				v[key] = "[媒体内容未保存]"
			} else {
				scrub(item)
			}
		}
	case []any:
		for _, item := range v {
			scrub(item)
		}
	}
}

// isEncodedMedia 只处理内嵌媒体的字符串 data，不删除正常响应 data 数组元信息。
func isEncodedMedia(value any) bool { _, ok := value.(string); return ok }

// upstreamErrorSummary 保留脱敏结构化错误，正文清理后仍可定位失败。
func upstreamErrorSummary(reason, body string) string {
	var response struct {
		Error   json.RawMessage
		Message string
	}
	if json.Unmarshal([]byte(body), &response) != nil {
		return reason
	}
	var detail struct{ Code, Type, Message string }
	if json.Unmarshal(response.Error, &detail) != nil {
		_ = json.Unmarshal(response.Error, &detail.Message)
	}
	message := detail.Message
	if message == "" {
		message = response.Message
	}
	code := detail.Code
	if code == "" {
		code = detail.Type
	}
	if code != "" && message != "" {
		message = code + ": " + message
	} else if code != "" {
		message = code
	}
	if message == "" || message == reason {
		return reason
	}
	if len(message) > 4096 {
		message = strings.ToValidUTF8(message[:4096], "�")
	}
	if reason == "" {
		return message
	}
	return reason + ": " + message
}

// logicalAttemptIncluded 判断一次尝试是否计入逻辑记录的总用量、费用与标准费用。
// 已实际向客户端写出正文的尝试、成功响应的尝试以及 Realtime 已建立的连接计入；
// 前序未交付正文的失败尝试（含拿到 HTTP 200 后前奏断流）不计入，也不把成功总账变为未知。
func logicalAttemptIncluded(protocol string, deliveredAttempt int, a Attempt) bool {
	if deliveredAttempt != 0 && deliveredAttempt == a.Number {
		return true
	}
	if strings.TrimPrefix(protocol, "openai:") == "realtime" {
		// Realtime 连接建立后每轮 response.done 的用量均为真实消耗，连接后续取消不抹除已发生用量。
		return a.Status == 101 || a.Status >= 200 && a.Status < 300 && a.Error == ""
	}
	return a.Error == "" && (a.Status >= 200 && a.Status < 300 || a.Status == 101 || a.Status == 0)
}
