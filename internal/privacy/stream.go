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
	queue     []responseEvent
	heldBytes int
}

// fragment 将跨事件占位符和原始输出字段关联。
type fragment struct {
	// field 和 key 指向待发事件，tail 是结尾的占位符前缀。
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
	return &Writer{turn: t, out: out, stream: stream, tails: make(map[string]fragment)}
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
		if err := w.drain(); err != nil {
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
	w.restoreFields(doc, "", "", false)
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
		if !w.restoreFields(doc, kind, "", false) {
			doc = nil
		}
	}
	if doc == nil && len(w.queue) == 0 {
		_, err := w.out.Write(block)
		return err
	}
	ev := responseEvent{prefix: prefix.Bytes(), body: doc}
	if doc == nil {
		ev.prefix = bytes.Clone(block)
	}
	w.queue = append(w.queue, ev)
	w.heldBytes += len(block)
	// 超出并行等待预算时保留未完成引用，防止不闭合的模板阻塞整个长流。
	if len(w.tails) == 0 || w.heldBytes >= 256<<10 || len(w.queue) >= 128 || kind == "content_block_stop" || kind == "message_stop" || strings.HasPrefix(kind, "response.complet") || doc == nil && strings.TrimSpace(strings.Join(lines, "")) == "[DONE]" {
		return w.drain()
	}
	return nil
}

// drain 按原序输出等待中的事件，不在写入失败后重新发送。
func (w *Writer) drain() error {
	queued := w.queue
	w.queue = nil
	w.heldBytes = 0
	clear(w.tails)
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

// restoreFields 通过事件类型及索引区分普通文本、思考块和独立工具参数。
func (w *Writer) restoreFields(value any, kind, lane string, tool bool) bool {
	changed := false
	switch m := value.(type) {
	case []any:
		for i, v := range m {
			index := any(i)
			if obj, ok := v.(map[string]any); ok && obj["index"] != nil {
				index = obj["index"]
			}
			if s, ok := v.(string); ok && tool {
				m[i] = w.turn.Restore(s)
				changed = true
				continue
			}
			if w.restoreFields(v, kind, fmt.Sprint(lane, "/", index), tool) {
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
			if arg && !w.turn.RestoreTools() {
				continue
			}
			s, ok := v.(string)
			if !ok {
				if w.restoreFields(v, kind, lane+"/"+k, arg) {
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
			if !strings.Contains(s, "{") {
				continue
			}
			if w.stream {
				if tail := partialAlias.FindString(s); tail != "" {
					w.tails[id] = fragment{m, k, tail}
					changed = true
				}
			}
			if arg && (k == "arguments" || k == "partial_json" || kind == "response.function_call_arguments.delta") {
				s = aliasRE.ReplaceAllStringFunc(s, func(p string) string {
					// JSON 字符串的内容再作为外层响应字段编码。
					b, _ := json.Marshal(w.turn.Restore(p))
					return string(b[1 : len(b)-1])
				})
			} else {
				s = w.turn.Restore(s)
			}
			m[k] = s
			changed = true
		}
	}
	return changed
}
