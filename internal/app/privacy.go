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
	// ToolText 为模拟工具收到的参数，拦截时无工具调用。
	ToolText string `json:"toolText"`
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
	result := PrivacyPreview{Text: out, Summary: t.Summary()}
	if !result.Summary.Blocked {
		result.ToolText = t.PreviewTool(out)
	}
	return result, nil
}

// PrivacyTrace 读取指定脱敏记录的正文消息对照，正文保留期满或未采集时返回状态。
func (s *VelaService) PrivacyTrace(ctx context.Context, id string) (records.PrivacyTrace, error) {
	store, err := s.recordStore()
	if err != nil {
		return records.PrivacyTrace{}, err
	}
	return store.PrivacyTrace(ctx, id)
}

// PrivacyReveal 是用户主动显示一条消息对照时返回的原值结果。
type PrivacyReveal struct {
	// Values 按该条对照中替换片段出现顺序对齐，原值已清理的位置为空串。
	Values []string `json:"values"`
	// Available、Missing 分别为当前仍可还原和已随会话清理的片段数。
	Available int `json:"available"`
	Missing   int `json:"missing"`
}

// RevealPrivacyComparison 仅在用户点开对照时解析本机仍在内存中的代号，不写回记录。
func (s *VelaService) RevealPrivacyComparison(ctx context.Context, id string, index int) (PrivacyReveal, error) {
	result := PrivacyReveal{Values: []string{}}
	if s.privacy == nil {
		return result, errors.New("隐私保护尚未初始化")
	}
	store, err := s.recordStore()
	if err != nil {
		return result, err
	}
	record, err := store.Get(ctx, id)
	if err != nil {
		return result, err
	}
	if record.Client == nil || record.Client.PrivacyComparison == nil || index < 0 || index >= len(record.Client.PrivacyComparison.Items) {
		return result, errors.New("消息对照已过期或不存在")
	}
	_, engine := s.privacy.Snapshot()
	for _, part := range record.Client.PrivacyComparison.Items[index].Parts {
		if part.Kind == "" {
			continue
		}
		value, ok := engine.Reveal(part.Alias)
		if ok {
			result.Values = append(result.Values, value)
			result.Available++
		} else {
			result.Values = append(result.Values, "")
			result.Missing++
		}
	}
	return result, nil
}

// PrivacyStats 统计本机日期区间内命中规则的逻辑请求。
func (s *VelaService) PrivacyStats(ctx context.Context, from, to int64, page int) (records.PrivacyPage, error) {
	return s.FilteredPrivacyStats(ctx, from, to, page, "", "")
}

// FilteredPrivacyStats 返回同一日期、信息类别及处理结果范围内的统计与当前页记录。
func (s *VelaService) FilteredPrivacyStats(ctx context.Context, from, to int64, page int, category, result string) (records.PrivacyPage, error) {
	store, err := s.recordStore()
	if err != nil {
		return records.PrivacyPage{}, err
	}
	return store.FilteredPrivacyStats(ctx, from, to, page, category, result)
}
