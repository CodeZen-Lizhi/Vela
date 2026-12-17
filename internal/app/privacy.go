package app

import (
	"context"
	"crypto/rand"
	"errors"
	"github.com/CodeZen-Lizhi/vela/internal/privacy"
	"github.com/CodeZen-Lizhi/vela/internal/records"
)

// PrivacyConfig 返回当前规则，不公开专用密钥和映射。
func (s *VelaService) PrivacyConfig() (privacy.Config, error) {
	if s.privacy == nil {
		return privacy.Config{}, errors.New("隐私保护尚未初始化")
	}
	c, _ := s.privacy.Snapshot()
	return c, nil
}

// SavePrivacy 保存规则，下一次请求生效。
func (s *VelaService) SavePrivacy(c privacy.Config) error {
	if s.privacy == nil {
		return errors.New("隐私保护尚未初始化")
	}
	return s.privacy.Save(c)
}

// ClearPrivacy 清空历史映射，正在执行的请求保留自己的快照。
func (s *VelaService) ClearPrivacy() error {
	if s.privacy == nil {
		return errors.New("隐私保护尚未初始化")
	}
	_, e := s.privacy.Snapshot()
	e.Clear()
	return nil
}

// PrivacyPreview 仅供当前窗口展示。
type PrivacyPreview struct {
	// Text、Summary 为替换后的文本和命中统计。
	Text    string                 `json:"text"`
	Summary privacy.PrivacySummary `json:"summary"`
}

// PreviewPrivacy 以独立临时密钥测试草稿，不影响运行中的会话。
func (s *VelaService) PreviewPrivacy(c privacy.Config, text string) (PrivacyPreview, error) {
	key := make([]byte, 32)
	rand.Read(key)
	e, err := privacy.NewEngine(c, key)
	if err != nil {
		return PrivacyPreview{}, err
	}
	t := e.Begin("")
	out := t.Mask(text)
	return PrivacyPreview{Text: out, Summary: t.Summary()}, nil
}

// PrivacyStats 统计本机日期区间内命中规则的逻辑请求。
func (s *VelaService) PrivacyStats(ctx context.Context, from, to int64, page int) (records.PrivacyPage, error) {
	store, err := s.recordStore()
	if err != nil {
		return records.PrivacyPage{}, err
	}
	return store.PrivacyStats(ctx, from, to, page)
}
