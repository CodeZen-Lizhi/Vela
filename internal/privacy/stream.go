package privacy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Writer 还原发往客户端的响应，流模式按完整 SSE 事件处理，结束时调用 Finish。
type Writer struct {
	// turn 负责本轮还原，out 仅连接客户端，stream 标记 SSE 或由 SSE 转发的 WS。
	turn   *Turn
	out    io.Writer
	stream bool
	// buf 收集单个普通响应或未结束的事件，offset 避免重复扫描。
	buf    bytes.Buffer
	offset int
	// tails 按内容块和工具索引隔离未完成占位符，queue 在等待时保留事件顺序。
	tails     map[string]fragment
	queue     []*responseEvent
	heldBytes int
	// prefixes 仅保留每条工具增量最近的路径前缀，用于跨事件判断主目录。
	prefixes map[string]string
}

// fragment 将跨事件占位符和原始输出字段关联。
type fragment struct {
	// owner 持有 field 所在的待发事件；field 和 key 指向待发事件，tail 是结尾的占位符前缀。
	owner     *responseEvent
	field     map[string]any
	key, tail string
}

// responseEvent 分离协议控制行和需要重编码的 JSON。
type responseEvent struct {
	// prefix 保留非 data 行或完整透传事件，body 为空时只发 prefix。
	prefix []byte
	body   map[string]any
}

// Writer 建立只在客户端输出端使用的还原器。
func (t *Turn) Writer(out io.Writer, stream bool) *Writer {
	return &Writer{turn: t, out: out, stream: stream, tails: make(map[string]fragment), prefixes: make(map[string]string)}
}

// Write 接收网关标准化的 LF 分隔事件，网络写入分片不要求落在 UTF-8 边界。
func (w *Writer) Write(p []byte) (int, error) {
	if !w.stream {
		return w.buf.Write(p)
	}
	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		end := bytes.Index(data[w.offset:], []byte("\n\n"))
		if end < 0 {
			w.offset = max(0, len(data)-1)
			return len(p), nil
		}
		block := w.buf.Next(w.offset + end + 2)
		w.offset = 0
		if err := w.event(block); err != nil {
			return len(p), err
		}
	}
}

// Flush 只刷新已完成输出，不截断分片。
func (w *Writer) Flush() {
	if f, ok := w.out.(interface{ Flush() }); ok {
		f.Flush()
	}
}

// Finish 在终态或断流时保留没有后续片段的原始尾部。
func (w *Writer) Finish() error {
	if w.stream {
		if w.buf.Len() > 0 {
			if err := w.event(append(w.buf.Bytes(), '\n', '\n')); err != nil {
				return err
			}
		}
		if err := w.drain(true); err != nil {
			return err
		}
		w.Flush()
		return nil
	}
	raw := w.buf.Bytes()
	if len(raw) == 0 {
		return nil
	}
	var doc map[string]any
	if !bytes.Contains(raw, []byte("{{")) && !bytes.Contains(raw, []byte(`\u007`)) || !decodeDocument(raw, &doc) {
		_, err := w.out.Write(raw)
		return err
	}
	w.restoreFields(doc, "", "", false, nil)
	return json.NewEncoder(w.out).Encode(doc)
}

// event 先识别心跳，再对 JSON 执行选择性还原。
func (w *Writer) event(block []byte) error {

	var lines []string
	var kind string
	var prefix bytes.Buffer
	for line := range strings.SplitSeq(strings.TrimSuffix(string(block), "\n\n"), "\n") {
		if text, ok := strings.CutPrefix(line, "data:"); ok {
			lines = append(lines, text)
			continue
		}
		if name, ok := strings.CutPrefix(line, "event:"); ok {
			kind = strings.TrimSpace(name)
		}
		prefix.WriteString(line + "\n")
	}
	var doc map[string]any
	if len(lines) == 0 {
		_, err := w.out.Write(block)
		return err
	}
	payload := strings.Join(lines, "\n")
	ev := &responseEvent{}
	if !decodeDocument([]byte(payload), &doc) {
		doc = nil
	}
	if doc != nil {
		if t, ok := doc["type"].(string); ok {
			kind = t
		}
		switch kind {
		case "ping", "keepalive", "response.in_progress", "response.queued":
			_, err := w.out.Write(block)
			return err
		}
		if !w.restoreFields(doc, kind, "", false, ev) {
			doc = nil
		}
	}
	if doc == nil && len(w.queue) == 0 && len(w.tails) == 0 {
		_, err := w.out.Write(block)
		return err
	}
	// 已还原或未完整还原字段的事件统一以结构体形式入队，未变更事件保留原始字节。
	ev.prefix = prefix.Bytes()
	ev.body = doc
	if doc == nil {
		ev.prefix = bytes.Clone(block)
	}
	w.queue = append(w.queue, ev)
	w.heldBytes += len(block)
	// 流或整条消息结束时强制清空；预算超限或局部内容块结束时只输出无未完成引用的其他事件，
	// 避免清空其他并行内容块仍在拼接的代号导致客户端收到半截裸代号。
	if kind == "message_stop" || strings.HasPrefix(kind, "response.complet") || doc == nil && strings.TrimSpace(strings.Join(lines, "")) == "[DONE]" {
		return w.drain(true)
	}
	if len(w.tails) == 0 || w.heldBytes >= 256<<10 || len(w.queue) >= 128 || kind == "content_block_stop" {
		return w.drain(false)
	}
	return nil
}

// drain 按原序输出等待中的事件，不在写入失败后重新发送。
// all 为 false 时保留仍被 w.tails 引用的事件，确保后续片段到达前不把半截代号发给客户端。
func (w *Writer) drain(all bool) error {
	if all {
		queued := w.queue
		w.queue = nil
		w.heldBytes = 0
		clear(w.tails)
		if err := w.writeEvents(queued); err != nil {
			return err
		}
		w.Flush()
		return nil
	}
	held := make(map[*responseEvent]bool, len(w.tails))
	for _, frag := range w.tails {
		held[frag.owner] = true
	}
	remaining := make([]*responseEvent, 0, len(w.tails))
	heldBytes := 0
	flushed := make([]*responseEvent, 0, len(w.queue))
	for _, ev := range w.queue {
		if held[ev] {
			remaining = append(remaining, ev)
			heldBytes += len(ev.prefix)
		} else {
			flushed = append(flushed, ev)
		}
	}
	w.queue = remaining
	w.heldBytes = heldBytes
	if err := w.writeEvents(flushed); err != nil {
		return err
	}
	w.Flush()
	return nil
}

// writeEvents 将已完成的事件批次编码写出。
func (w *Writer) writeEvents(queued []*responseEvent) error {
	for _, ev := range queued {
		data := ev.prefix
		if ev.body != nil {
			body, err := json.Marshal(ev.body)
			if err != nil {
				return errors.New("还原响应编码失败")
			}
			data = append(data, "data: "...)
			data = append(data, body...)
			data = append(data, '\n', '\n')
		}
		if _, err := w.out.Write(data); err != nil {
			return err
		}
	}
	return nil
}

// partialAlias 仅匹配可能成为本机占位符的尾部。
var partialAlias = regexp.MustCompile(`(?:\{|\{\{(?:[A-Z][A-Z0-9_]{0,23}(?:_(?:[a-z2-7]{0,15}|[a-z2-7]{16}\}?))?)?)$`)

// restoreFields 通过事件类型及索引区分普通文本、思考块和独立工具参数；owner 用于登记跨事件未完成片段。
func (w *Writer) restoreFields(value any, kind, lane string, tool bool, owner *responseEvent) bool {
	changed := false
	switch m := value.(type) {
	case []any:
		for i, v := range m {
			index := any(i)
			if obj, ok := v.(map[string]any); ok && obj["index"] != nil {
				index = obj["index"]
			}
			if s, ok := v.(string); ok && tool {
				m[i] = w.toolValue(s, "", false)
				changed = true
				continue
			}
			if w.restoreFields(v, kind, fmt.Sprint(lane, "/", index), tool, owner) {
				changed = true
			}
		}
	case map[string]any:
		if !tool {
			if opaqueBlock(m) {
				return false
			}
			if typ, ok := m["type"].(string); ok && typ != "function" && typ != "custom" {
				kind = typ
			}
			if w.stream {
				lane += fmt.Sprintf("/%v/%v/%v/%v", m["index"], m["output_index"], m["content_index"], m["summary_index"])
			}
		}
		for k, v := range m {
			arg := tool || k == "args" || k == "arguments" || k == "input" || k == "partial_json" || k == "action" || k == "code" || k == "command" || k == "delta" && (kind == "response.function_call_arguments.delta" || kind == "response.custom_tool_call_input.delta")
			if arg && !w.turn.RestoreTools() && len(w.turn.engine.config.ToolRestore) == 0 {
				continue
			}
			s, ok := v.(string)
			if !ok {
				if w.restoreFields(v, kind, lane+"/"+k, arg, owner) {
					changed = true
				}
				continue
			}
			if !arg {
				switch k {
				case "text", "content", "refusal", "reasoning", "reasoning_content":
				case "delta":
					if kind != "response.output_text.delta" && kind != "response.reasoning_text.delta" && kind != "response.reasoning_summary_text.delta" && kind != "response.refusal.delta" {
						continue
					}
				default:
					continue
				}
			}
			id := lane + "/" + kind + "/" + k
			if prev, found := w.tails[id]; found {
				prev.field[prev.key] = strings.TrimSuffix(prev.field[prev.key].(string), prev.tail)
				s = prev.tail + s
				delete(w.tails, id)
				changed = true
			}
			if !strings.Contains(s, "{") && !(arg && w.stream) {
				continue
			}
			if w.stream {
				if tail := partialAlias.FindString(s); tail != "" {
					w.tails[id] = fragment{owner, m, k, tail}
					changed = true
				}
			}
			if arg {
				encoded := k == "arguments" || k == "partial_json" || kind == "response.function_call_arguments.delta"
				s = w.toolValue(s, id, encoded)
			} else {
				s = w.turn.Restore(s)
			}
			m[k] = s
			changed = true
		}
	}
	return changed
}

// pathValue 限制默认写回字符，避免把命令分隔符等带进工具命令。
var pathValue = regexp.MustCompile(`^[-./_\pL\pN ]+$`)

// PreviewTool 复用客户端写回逻辑，模拟模型原样返回代号的工具参数。
func (t *Turn) PreviewTool(text string) string {
	return t.Writer(io.Discard, false).toolValue(text, "", false)
}

// toolValue 按当前请求的策略恢复工具参数，内嵌 JSON 需要再次转义。
func (w *Writer) toolValue(s, id string, encoded bool) string {
	prefix := w.prefixes[id]
	if w.stream && id != "" && !w.turn.RestoreTools() {
		complete := s
		if frag, ok := w.tails[id]; ok {
			complete = strings.TrimSuffix(s, frag.tail)
		}
		last := prefix + complete
		w.prefixes[id] = last[max(0, len(last)-16):]
	}
	var out strings.Builder
	cursor := 0
	for _, pos := range aliasRE.FindAllStringIndex(s, -1) {
		p := s[pos[0]:pos[1]]
		if !w.turn.RestoreTools() {
			before := strings.ToLower(strings.ReplaceAll(prefix+s[max(0, pos[0]-16):pos[0]], "\\", "/"))
			before = strings.ReplaceAll(before, "//", "/")
			home := strings.HasSuffix(before, "/users/") || strings.HasSuffix(before, "/home/")
			// 按完整类型判断，避免同前缀的自定义规则进入路径还原。
			kind := p[2 : len(p)-19]
			mode := w.turn.engine.config.ToolRestore[kind]
			if mode != "restore" && !(home && mode == "path") {
				continue
			}
			if v, ok := w.turn.values[p]; ok && (w.turn.aliases[v] != p || (kind == "WORKDIR" || mode == "path") && !pathValue.MatchString(v)) {
				continue
			}
		}
		value := w.turn.Restore(p)
		if encoded {
			b, _ := json.Marshal(value)
			value = string(b[1 : len(b)-1])
		}
		out.WriteString(s[cursor:pos[0]])
		out.WriteString(value)
		cursor = pos[1]
	}
	if cursor == 0 {
		return s
	}
	out.WriteString(s[cursor:])
	return out.String()
}
