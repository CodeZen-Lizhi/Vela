package privacy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"maps"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Engine 持有一个配置版本的规则、内存映射和文本扫描缓存。
type Engine struct {
	// config、key、rules、allow 在初始化后只读，密钥仅用于生成别名。
	config Config
	key    []byte
	rules  []matcher
	allow  map[string]bool
	// mu 保护会话表和扫描缓存；缓存仅保存位置，不保存文本。
	mu       sync.Mutex
	sessions map[string]*dictionary
	cache    map[[32]byte][]match
}

// dictionary 只由一个会话共享，驱逐不影响持有它的在途请求。
type dictionary struct {
	// last 受 Engine.mu 保护，记录上次请求或查看时间；ephemeral 表示无会话标识的请求级范围。
	last      time.Time
	ephemeral bool
	// mu 保护双向索引，bytes 统计原值总字节。
	mu      sync.Mutex
	values  map[string]string
	aliases map[string]string
	bytes   int
}

// Turn 为单次逻辑请求持有还原快照和统计，单线程操作。
type Turn struct {
	// engine、scope、dict 固定规则、作用域与共享字典。
	engine *Engine
	scope  string
	dict   *dictionary
	// aliases、values 保存本轮双向索引，seen 对已替换值去重，summary 保存逻辑请求累计结果。
	aliases, values map[string]string
	seen            map[string]bool
	summary         Summary
	// capturing、captures 仅在 Request 扫描期间收集正文片段；comparison 释放捕获原值后的安全快照。
	capturing  bool
	captures   []captureEntry
	comparison *ComparisonSet
}

// NewEngine 验证设置并预编译规则；调用方控制是否开启保护，以便关停时也能预览。
func NewEngine(c Config, key []byte) (*Engine, error) {
	if len(key) < 32 {
		return nil, errors.New("脱敏密钥无效")
	}
	c.ToolRestore = maps.Clone(c.ToolRestore)
	if c.ToolRestore == nil && !c.RestoreTools {
		c.ToolRestore = map[string]string{"USERNAME": "path", "WORKDIR": "restore"}
	}
	if c.ToolRestore != nil {
		c.RestoreTools = false
	}
	for kind, mode := range c.ToolRestore {
		if mode != "keep" && mode != "restore" && !(kind == "USERNAME" && mode == "path") {
			return nil, errors.New("工具参数还原方式无效")
		}
	}
	e := &Engine{config: c, key: append([]byte(nil), key...), allow: map[string]bool{}}
	e.config.Actions = maps.Clone(c.Actions)
	e.config.Rules = append([]Rule(nil), c.Rules...)
	if len(c.Allow) > 1024 || len(c.Words) > 1024 || len(c.Rules) > 64 {
		return nil, errors.New("脱敏词和白名单各最多 1024 项，正则最多 64 条")
	}
	for _, v := range c.Allow {
		if v = strings.TrimSpace(v); v != "" {
			e.allow[v] = true
		}
	}
	if err := e.compile(c); err != nil {
		return nil, err
	}
	e.Clear()
	return e, nil
}

// Clear 清除历史映射及扫描缓存，保留正在响应的请求快照。
func (e *Engine) Clear() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sessions = map[string]*dictionary{}
	e.cache = map[[32]byte][]match{}
}

// Reveal 仅在当前进程仍保留该代号映射时返回原值，过期或未知代号返回不可用。
func (e *Engine) Reveal(alias string) (string, bool) {
	if !aliasRE.MatchString(alias) {
		return "", false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	for id, d := range e.sessions {
		if now.Sub(d.last) > 24*time.Hour {
			delete(e.sessions, id)
			continue
		}
		d.mu.Lock()
		value, ok := d.values[alias]
		d.mu.Unlock()
		if ok {
			d.last = now
			return value, true
		}
	}
	return "", false
}

// Begin 以外部认证后的会话标识划分作用域，无标识时仅当前请求可还原。
func (e *Engine) Begin(scope string) *Turn {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	oldest, oldestEphemeral := "", ""
	for id, d := range e.sessions {
		if now.Sub(d.last) > 24*time.Hour {
			delete(e.sessions, id)
			continue
		}
		if oldest == "" || d.last.Before(e.sessions[oldest].last) {
			oldest = id
		}
		if d.ephemeral && (oldestEphemeral == "" || d.last.Before(e.sessions[oldestEphemeral].last)) {
			oldestEphemeral = id
		}
	}
	ephemeral := scope == ""
	if ephemeral {
		scope = rand.Text()
	}
	d := e.sessions[scope]
	if d == nil {
		d = &dictionary{aliases: map[string]string{}, values: map[string]string{}, ephemeral: ephemeral}
		if len(e.sessions) >= 128 {
			victim := oldestEphemeral
			if victim == "" {
				victim = oldest
			}
			delete(e.sessions, victim)
		}
		e.sessions[scope] = d
	}
	d.last = now
	d.mu.Lock()
	defer d.mu.Unlock()
	return &Turn{engine: e, scope: scope, dict: d, aliases: maps.Clone(d.aliases), values: maps.Clone(d.values), seen: map[string]bool{}, summary: Summary{Kinds: map[string]int{}}}
}

// RestoreTools 表示本轮是否允许工具参数还原全部类型。
func (t *Turn) RestoreTools() bool { return t.engine.config.RestoreTools }

// Summary 返回本轮累计命中和未还原计数的快照。
func (t *Turn) Summary() Summary {
	s := t.summary
	s.Kinds = maps.Clone(s.Kinds)
	return s
}

// aliasRE 限定 Vela 可以还原的完整别名形状。
var aliasRE = regexp.MustCompile(`\{\{[A-Z][A-Z0-9_]{0,23}_[a-z2-7]{16}\}\}`)

// Restore 仅还原本轮已知的值，标识未知或失效时原样保留。
func (t *Turn) Restore(s string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return aliasRE.ReplaceAllStringFunc(s, func(p string) string {
		if v, ok := t.values[p]; ok {
			return v
		}
		t.summary.Unresolved++
		return p
	})
}

// restrictAlias 同值命中多个类型时，已有映射只能收紧工具权限。
func (t *Turn) restrictAlias(previous, kind string) bool {
	if previous == "" {
		return false
	}
	modes := t.engine.config.ToolRestore
	old := modes[previous[2:len(previous)-19]]
	next := modes[kind]
	return old == "restore" && next != "restore" || old == "path" && next != "path" && next != "restore"
}

// alias 同一作用域内复用代号，权限收紧时保留旧代号的正文还原能力。
func (t *Turn) alias(kind, v string) string {
	if p := t.aliases[v]; p != "" && !t.restrictAlias(p, kind) {
		return p
	}
	h := hmac.New(sha256.New, t.engine.key)
	h.Write([]byte(t.scope + "\x00" + kind + "\x00" + v))
	p := "{{" + kind + "_" + strings.ToLower(base32.StdEncoding.EncodeToString(h.Sum(nil)[:10])) + "}}"
	d := t.dict
	d.mu.Lock()
	defer d.mu.Unlock()
	if previous := d.aliases[v]; previous != "" && !t.restrictAlias(previous, kind) {
		p = previous
	}
	if x := d.values[p]; x != "" && x != v {
		t.summary.Blocked = true
		return "[REDACTED]"
	}
	v = strings.Clone(v)
	if d.values[p] == "" && len(d.values) < 4096 && d.bytes+len(v) <= 1<<20 {
		d.aliases[v] = p
		d.values[p] = v
		d.bytes += len(v)
	}
	t.values[p] = v
	t.aliases[v] = p
	return p
}

// Mask 对单段普通文本执行规则。
func (t *Turn) Mask(s string) string { return t.MaskField("", s) }

// MaskField 结合工具字段名和文本识别，重叠时优先较长匹配并覆盖相交的敏感部分。
func (t *Turn) MaskField(field, s string) string { return t.maskField(field, s, nil) }

// maskField 保留正文路径，只在 Request 扫描期间收集不含原值的对照片段。
func (t *Turn) maskField(field, s string, path []string) string {
	if s == "" {
		return s
	}
	start := time.Now()
	defer func() { t.summary.Micros += time.Since(start).Microseconds() }()
	e := t.engine
	hits := e.scan(s)
	if field != "" && !dummy(s) {
		if k, action := e.fieldRule(field, s); action != "off" {
			hits = append(hits, match{0, len(s), k, action})
		}
	}
	// 对同一文本中失去字段上下文的重复值，同一轮即生效。
	known := t.aliases
	for _, h := range hits {
		v := s[h.lo:h.hi]
		if len(v) < 8 || h.kind == "TERM" || e.allow[v] || known[v] != "" {
			continue
		}
		t.alias(h.kind, v)
	}
	for v, p := range known {
		kind := p[2 : len(p)-19]
		if len(v) < 8 || kind == "TERM" {
			continue
		}
		for offset := 0; offset < len(s); {
			n := strings.Index(s[offset:], v)
			if n < 0 {
				break
			}
			lo := offset + n
			offset = lo + len(v)
			if lo > 0 && isASCIIWord(s[lo-1]) || offset < len(s) && isASCIIWord(s[offset]) {
				continue
			}
			if (kind == "PHONE" || kind == "PUBLIC_IP" || kind == "PRIVATE_IP") && !validHit(kind, s, lo, offset, false) {
				continue
			}
			action := e.config.Actions[kind]
			if action == "" {
				for _, rule := range e.config.Rules {
					if rule.Name == kind {
						action = rule.Action
						break
					}
				}
			}
			hits = append(hits, match{lo, offset, kind, action})
		}
	}
	if len(hits) == 0 {
		return s
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.lo == b.lo {
			return a.hi > b.hi
		}
		return a.lo < b.lo
	})
	reserved := aliasRE.FindAllStringIndex(s, -1)
	var out strings.Builder
	cursor := 0
	var chosen []match
	for _, h := range hits {
		for len(reserved) > 0 && reserved[0][1] <= h.lo {
			reserved = reserved[1:]
		}
		if len(reserved) > 0 && h.lo >= reserved[0][0] && h.hi <= reserved[0][1] {
			continue
		}
		if e.allow[s[h.lo:h.hi]] {
			continue
		}
		if h.action == "block" {
			t.summary.Blocked = true
		}
		if n := len(chosen); n > 0 && h.lo < chosen[n-1].hi {
			chosen[n-1].hi = max(h.hi, chosen[n-1].hi)
			continue
		}
		chosen = append(chosen, h)
	}
	var parts []ComparisonPart
	for _, h := range chosen {
		v := s[h.lo:h.hi]
		p := t.alias(h.kind, v)
		if cursor == 0 {
			out.Grow(len(s) + len(p))
		}
		if t.capturing && h.lo > cursor {
			parts = append(parts, ComparisonPart{Text: s[cursor:h.lo]})
		}
		out.WriteString(s[cursor:h.lo])
		out.WriteString(p)
		cursor = h.hi
		if t.capturing {
			parts = append(parts, ComparisonPart{Kind: h.kind, Masked: "***", Alias: p})
		}
		t.summary.Hits++
		t.summary.Kinds[h.kind]++
		t.seen[p] = true
	}
	if cursor == 0 {
		return s
	}
	t.summary.Distinct = len(t.seen)
	out.WriteString(s[cursor:])
	if t.capturing {
		if cursor < len(s) {
			parts = append(parts, ComparisonPart{Text: s[cursor:]})
		}
		t.captures = append(t.captures, captureEntry{path: append([]string(nil), path...), parts: parts})
	}
	return out.String()
}
