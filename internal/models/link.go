package models

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// ListWithMatches 在列表快照附加当前缓存中的候选，无需联网或写入数据库。
func (s *Store) ListWithMatches(ctx context.Context) ([]Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		m := &list[i]
		m.CatalogMatch = s.catalogMatch(m)
		m.MatchIgnored = m.CatalogMatch != nil && m.IgnoredSourceKey == m.CatalogMatch.SourceKey
	}
	return list, nil
}

// catalogMatch 在模型锁内匹配同类型的精确来源或规范型号，优先官方和直接命中，避免错误跨厂商关联。
func (s *Store) catalogMatch(m *Model) *CatalogEntry {
	if m.ProviderID != "" || m.Source != "" {
		return nil
	}
	var best *CatalogEntry
	for i := range s.catalog {
		e := &s.catalog[i]
		if e.Deprecated || e.Problem != "" || e.Kind != m.Kind || e.SourceKey == "" || m.ManufacturerID != "" && e.ProviderID != m.ManufacturerID {
			continue
		}
		_, canonical, _ := strings.Cut(e.CanonicalID, "/")
		if e.ModelID != m.ModelID && canonical != m.ModelID {
			continue
		}
		if best == nil || e.Official && !best.Official || e.Official == best.Official && best.ModelID != m.ModelID && e.ModelID == m.ModelID {
			best = e
		}
	}
	return best
}

// Link 在同一锁内核对模型版本、候选和价格快照，只从当前可信缓存建立来源。
func (s *Store) Link(ctx context.Context, id string, revision int64, entry CatalogEntry, action string) (Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.get(ctx, id)
	if err != nil {
		return Model{}, err
	}
	e := s.catalogMatch(&m)
	if m.Revision != revision || e == nil || !sameCandidate(e, &entry) {
		return Model{}, errors.New("模型或目录已更新，请重新查看匹配信息")
	}
	switch action {
	case "ignore":
		m.IgnoredSourceKey = e.SourceKey
		saved, err := s.save(ctx, m)
		if err != nil {
			return Model{}, err
		}
		saved.CatalogMatch, saved.MatchIgnored = e, true
		return saved, nil
	case "keep", "replace":
		m.attachCatalog(e, action == "keep")
	default:
		return Model{}, errors.New("请选择有效的目录关联操作")
	}
	if err := validatePricing(m.Pricing); err != nil {
		return Model{}, err
	}
	return s.save(ctx, m)
}

// sameCandidate 仅核对关联影响的资料和价格，避免空切片经过桌面序列化后产生误报。
func sameCandidate(a, b *CatalogEntry) bool {
	if a.SourceKey != b.SourceKey || a.ProviderID != b.ProviderID || a.ModelID != b.ModelID || a.Kind != b.Kind || a.CanonicalID != b.CanonicalID || a.Context != b.Context || !slices.Equal(a.Capabilities, b.Capabilities) {
		return false
	}
	for _, g := range groups {
		if !sameGroup(a.Pricing, b.Pricing, g) {
			return false
		}
	}
	return true
}

// attachCatalog 保留本地稳定身份和名称；保留价格时按基础维度补缺，复杂组整体保护。
func (m *Model) attachCatalog(e *CatalogEntry, keep bool) {
	m.EditRevision++
	m.Source, m.SourceKey, m.SourceModelID = catalogSource, e.SourceKey, e.ModelID
	m.SourceAvailable, m.Official, m.CanonicalID = true, e.Official, e.CanonicalID
	m.ProviderID, m.ProviderName = e.ProviderID, e.ProviderName
	m.ManufacturerID, m.ManufacturerName, m.IgnoredSourceKey = "", "", ""
	m.SyncedAt = time.Now().UTC().Format(time.RFC3339)
	m.Family, m.Warnings = e.Family, e.Warnings
	if m.Context == 0 {
		m.Context = e.Context
	}
	if len(m.Capabilities) == 0 {
		m.Capabilities = e.Capabilities
	}
	local := m.Pricing
	m.SourcePricing = e.Pricing
	m.Pricing = clonePricing(e.Pricing)
	m.Overrides = []string{}
	if !keep {
		return
	}
	for _, g := range groups {
		if hasGroup(local, g) {
			mergeSourceGroup(&m.Pricing, local, g)
			if !sameGroup(m.Pricing, e.Pricing, g) {
				m.Overrides = append(m.Overrides, g)
			}
		}
	}
}
