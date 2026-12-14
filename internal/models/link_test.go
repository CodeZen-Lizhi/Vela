package models

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// TestConfirmPricing 验证三个桌面写入路径均要求核心价格，明确零价、暂时跳过和部分价可区分。
func TestConfirmPricing(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.sqlite"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	draft := Create{ModelID: "local", Name: "Local", Kind: "chat", Pricing: Pricing{Base: []Rate{{Key: "input", Unit: "million_tokens"}}}}
	if _, err = s.ConfirmCreate(ctx, draft); !errors.Is(err, errMissingPricing) {
		t.Fatalf("未拒绝缺价 %v", err)
	}
	draft.SkipPricing = true
	m, err := s.ConfirmCreate(ctx, draft)
	if err != nil || len(m.Pricing.Base) != 1 {
		t.Fatalf("跳过应保留输入价格 %+v %v", m, err)
	}
	edit := Edit{ID: m.ID, Revision: m.Revision, Name: m.Name, Pricing: m.Pricing}
	if _, err = s.ConfirmUpdate(ctx, edit); !errors.Is(err, errMissingPricing) {
		t.Fatalf("编辑未拒绝缺价 %v", err)
	}
	edit.Pricing.Base = append(edit.Pricing.Base, Rate{Key: "output", Unit: "million_tokens"})
	if _, err = s.ConfirmUpdate(ctx, edit); err != nil {
		t.Fatal(err)
	}
	s.catalog = []CatalogEntry{{ModelID: "other", Name: "Other", Kind: "chat", ProviderID: "vendor", Pricing: draft.Pricing}}
	if _, err = s.QuickAdd(ctx, "vendor", "other"); !errors.Is(err, errMissingPricing) {
		t.Fatalf("快捷添加未拒绝缺价 %v", err)
	}
	s.catalog[0].Pricing = edit.Pricing
	if _, err = s.QuickAdd(ctx, "vendor", "other"); err != nil {
		t.Fatalf("明确零价应允许添加 %v", err)
	}
}

// TestLinkModel 在真实 SQLite 与隔离目录中覆盖忽略持久化、过期拒绝、两种价格决策及后续同步。
func TestLinkModel(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"acme":{"id":"acme","name":"Acme","models":{
		"test":{"name":"Test","canonical_model_id":"acme/test","limit":{"context":64000},"cost":{"input":1,"output":5,"cache_read":0.5}},
		"replace":{"name":"Replace","cost":{"input":2,"output":8}}}}}`))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "test.sqlite")
	s, err := Open(path, server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	draft := Create{ModelID: "test", Name: "Custom", Kind: "chat", ManufacturerID: "acme", ManufacturerName: "Acme", Capabilities: []string{"image"}, Pricing: Pricing{Base: []Rate{{Key: "input", Unit: "million_tokens", Price: 0}, {Key: "output", Unit: "million_tokens", Price: 7}}}}
	manual, err := s.ConfirmCreate(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Catalog(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListWithMatches(ctx)
	if err != nil || len(list) != 1 || list[0].CatalogMatch == nil || list[0].ProviderID != "" || list[0].ManufacturerID != "acme" {
		t.Fatalf("未正确匹配 %+v %v", list, err)
	}
	e := *list[0].CatalogMatch
	stale := e
	stale.Pricing = clonePricing(e.Pricing)
	stale.Pricing.Base[0].Price = 200
	if _, err = s.Link(ctx, manual.ID, manual.Revision, stale, "replace"); err == nil {
		t.Fatal("未经核对的价格不应覆盖本地")
	}
	if _, err = s.Link(ctx, manual.ID, manual.Revision, e, "ignore"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path, server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	list, err = s.ListWithMatches(ctx)
	if err != nil || len(list) != 1 || list[0].CatalogMatch == nil || !list[0].MatchIgnored {
		t.Fatalf("忽略未持久化 %+v %v", list, err)
	}
	if _, err = s.Link(ctx, manual.ID, manual.Revision, e, "replace"); err == nil {
		t.Fatal("过期版本不应可写")
	}
	m, err := s.Link(ctx, manual.ID, list[0].Revision, e, "keep")
	if err != nil || m.ID != manual.ID || m.Name != "Custom" || m.Context != 64000 || !contains(m.Capabilities, "image") || m.SourceKey != "acme/test" || !contains(m.Overrides, "base") || len(m.Pricing.Base) != 3 || m.Pricing.Base[0].Price != 0 || m.Pricing.Base[1].Price != 7 || m.Pricing.Base[2].Price != 0.5 {
		t.Fatalf("保留并补充失败 %+v %v", m, err)
	}
	draft.ModelID = "replace"
	other, err := s.ConfirmCreate(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	candidate := s.catalogMatch(&other)
	if candidate == nil {
		t.Fatal("缺少替换候选")
	}
	replaced, err := s.Link(ctx, other.ID, other.Revision, *candidate, "replace")
	if err != nil || len(replaced.Overrides) > 0 || replaced.Pricing.Base[0].Price != 2 {
		t.Fatalf("替换失败 %+v %v", replaced, err)
	}
	result, err := s.Sync(ctx)
	if err != nil || result.Updated != 2 {
		t.Fatalf("关联后同步失败 %+v %v", result, err)
	}
	saved, err := s.get(ctx, m.ID)
	if err != nil || saved.Pricing.Base[0].Price != 0 || saved.Pricing.Base[1].Price != 7 {
		t.Fatalf("同步覆盖用户价格 %+v %v", saved, err)
	}
}
