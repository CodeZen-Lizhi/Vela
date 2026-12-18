package privacy

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/credentials"
)

// Settings 只在配置成功加密写入后发布新的引擎。
type Settings struct {
	// mu 串行化保存与快照读取，不覆盖在途请求。
	mu sync.RWMutex
	// store、saved 是凭据库及最近提交的配置。
	store *credentials.Store
	saved savedConfig
	// engine 是当前规则版本。
	engine *Engine
}

// savedConfig 将专用密钥与规则作为一份加密凭据原子保存。
type savedConfig struct {
	// Key 不对桌面绑定公开。
	Key []byte
	// Policy 是用户可编辑的设置。
	Policy Config
}

// configEntry 隔离网关认证和脱敏配置。
const configEntry = "privacy-policy-v1"

// Load 首次使用时默认关闭，已有配置损坏时拒绝静默关闭保护。
func Load(store *credentials.Store) (*Settings, error) {
	s := &Settings{store: store}
	data, err := store.Get(configEntry)
	if errors.Is(err, credentials.ErrNotFound) {
		s.saved.Policy = Config{Secrets: true, Words: []string{}, Allow: []string{}, Rules: []Rule{}, Actions: map[string]string{}}
		s.saved.Key = make([]byte, 32)
		rand.Read(s.saved.Key)
	} else if err != nil {
		return nil, err
	} else if json.Unmarshal(data, &s.saved) != nil {
		return nil, errors.New("隐私配置损坏")
	}
	// 已保存的旧版关闭选项保持不还原，首次使用则采用引擎的路径默认值。
	if data != nil && s.saved.Policy.ToolRestore == nil && !s.saved.Policy.RestoreTools {
		s.saved.Policy.ToolRestore = map[string]string{}
	}
	s.engine, err = NewEngine(s.saved.Policy, s.saved.Key)
	if err == nil {
		s.saved.Policy.ToolRestore = maps.Clone(s.engine.config.ToolRestore)
	}
	return s, err
}

// Snapshot 获取当前只读配置和引擎。
func (s *Settings) Snapshot() (Config, *Engine) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.saved.Policy
	c.ToolRestore = maps.Clone(c.ToolRestore)
	return c, s.engine
}

// Save 先校验草稿，再替换本机配置。
func (s *Settings) Save(c Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := savedConfig{Key: s.saved.Key, Policy: c}
	engine, err := NewEngine(c, next.Key)
	if err != nil {
		return err
	}
	next.Policy.ToolRestore = maps.Clone(engine.config.ToolRestore)
	next.Policy.RestoreTools = engine.config.RestoreTools
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err = s.store.Set(configEntry, data); err != nil {
		return err
	}
	s.engine, s.saved = engine, next
	return nil
}

// SetDuration 统计整轮解析和替换时间，不计上游耗时。
func (t *Turn) SetDuration(d time.Duration) { t.summary.Micros = d.Microseconds() }

// Diagnostic 返回本请求独立的记录清理函数，错误中的新值不加入会话、也不计入请求命中。
func (t *Turn) Diagnostic() func(string) string {
	if t == nil {
		return nil
	}
	d := t.engine.Begin("")
	d.aliases = maps.Clone(t.aliases)
	var mu sync.Mutex
	return func(text string) string {
		mu.Lock()
		defer mu.Unlock()
		if text == "" {
			return text
		}
		if strings.HasPrefix(text, "data:") || strings.HasPrefix(text, "event:") || strings.HasPrefix(text, ":") {
			lines := strings.Split(text, "\n")
			for i, line := range lines {
				if value, ok := strings.CutPrefix(line, "data:"); ok {
					lines[i] = "data: " + d.cleanText(strings.TrimSpace(value))
				} else {
					lines[i] = d.Mask(line)
				}
			}
			return strings.Join(lines, "\n")
		}
		return d.cleanText(text)
	}
}

// cleanText 在解码后清理诊断字段，避免在 JSON 语法和转义符中间替换。
func (d *Turn) cleanText(text string) string {
	if strings.HasPrefix(text, "{") && json.Valid([]byte(text)) {
		body, err := d.Request([]byte(text))
		if err != nil {
			return "[REDACTED]"
		}
		return string(body)
	}
	return d.Mask(text)
}
