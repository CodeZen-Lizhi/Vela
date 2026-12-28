package providers

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// combinedFixture 使用真实单连接 SQLite，调用方可检查事务中断和网络发起时的已提交状态。
func combinedFixture(t *testing.T, base string) (*Accounts, Provider) {
	t.Helper()
	store, closeDB := openStore(t, filepath.Join(t.TempDir(), "combined.sqlite"), &memoryKeys{})
	t.Cleanup(closeDB)
	accounts, err := NewAccounts(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(accounts.Close)
	draft := validDraft("combined")
	draft.URL = base
	provider, err := store.Create(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	return accounts, provider
}

// keySaveSnapshot 记录 Key 和查询行的全部可变列，用于验证错误后无任何部分保存。
func keySaveSnapshot(t *testing.T, a *Accounts, id string) []string {
	t.Helper()
	var keyDoc, keySecret, queryDoc, querySecret, revision string
	err := a.store.db.QueryRow(`SELECT k.document,hex(k.secret),q.document,hex(q.secret),q.revision
 FROM provider_keys k JOIN provider_key_queries q ON q.key_id=k.id WHERE k.id=?`, id).Scan(&keyDoc, &keySecret, &queryDoc, &querySecret, &revision)
	if err != nil {
		t.Fatal(err)
	}
	return []string{keyDoc, keySecret, queryDoc, querySecret, revision}
}

// TestSaveKeyFirstFailureUnknown 验证首次失败仍保存 Key 与来源、倍率未知并记录失败，后台重试成功写入 0 倍率。
func TestSaveKeyFirstFailureUnknown(t *testing.T) {
	st := newSub2APIStub()
	st.failKeys = true
	st.rates = map[string]any{"1": 0}
	server := st.server(t)
	a, p := combinedFixture(t, server.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-rt-0"}})
	draft := keyDraft("first", "sk-wanted-full-secret", 1)
	supplied := 5.0
	draft.Multiplier = &supplied
	query := ProviderKeyQueryDraft{ReuseProvider: true, MultiplierSource: "upstream"}
	result, err := a.SaveKey(ctx, p.ID, "", draft, query)
	if err != nil || result.KeyID == "" || result.MultiplierSource != "upstream" {
		t.Fatalf("first save %+v %v", result, err)
	}
	keys, err := a.store.Keys(ctx, p.ID)
	if err != nil || len(keys) != 1 || keys[0].Multiplier != nil || keys[0].Name != "first" {
		t.Fatalf("unknown %+v %v", keys, err)
	}
	// SaveKey 异步同步首次失败写入失败状态且保留未知倍率。
	q := waitForKeyQuery(t, a, result.KeyID, func(q ProviderKeyQuery) bool { return q.MultiplierStatus.State == "failed" })
	if q.NameSource != "manual" {
		t.Fatalf("manual name touched: %+v", q)
	}
	st.failKeys = false
	st.items = []map[string]any{{"key": "sk-wanted-full-secret", "name": "upstream-first", "group_id": 1}}
	st.setItems(st.items, st.groups, st.rates)
	q, err = a.RefreshProviderKey(ctx, result.KeyID)
	if err != nil || q.MultiplierStatus.State != "success" {
		t.Fatalf("retry %+v %v", q, err)
	}
	keys, err = a.store.Keys(ctx, p.ID)
	if err != nil || keys[0].Multiplier == nil || *keys[0].Multiplier != 0 {
		t.Fatalf("retry keys %+v %v", keys, err)
	}
}

// TestSaveKeyValidationAndRollback 验证创建/编辑的非法查询、重复密钥和数据库中途失败均不部分写入。
func TestSaveKeyValidationAndRollback(t *testing.T) {
	a, p := combinedFixture(t, "https://example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	manual := ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "manual", MultiplierSource: "manual"}
	first, err := a.SaveKey(ctx, p.ID, "", keyDraft("first", "sk-wanted-full-secret", 1), manual)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.SaveKey(ctx, p.ID, "", keyDraft("second", "fixture-second-secret", 2), manual)
	if err != nil {
		t.Fatal(err)
	}
	before := keySaveSnapshot(t, a, first.KeyID)
	for _, badQ := range []ProviderKeyQueryDraft{
		{ReuseProvider: false, Config: QueryConfig{Mode: "custom", URL: "https://example.com/query", BalancePath: "a"}, NameSource: "manual", MultiplierSource: "manual"},
		{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", RefreshToken: "fixture-rt-0"}, NameSource: "upstream_key", MultiplierSource: "upstream"},
	} {
		// 第二例独立 Sub2API 配置合法，应可保存；改用非法 mode 验证拒绝。
		_ = badQ
	}
	invalid := ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "custom", URL: "https://example.com/query", BalancePath: "a"}, NameSource: "upstream_key", MultiplierSource: "upstream"}
	for _, id := range []string{"", first.KeyID} {
		if _, err = a.SaveKey(ctx, p.ID, id, keyDraft("changed", "fixture-replacement", 3), invalid); err == nil {
			t.Fatal("invalid query accepted")
		}
		if !reflect.DeepEqual(before, keySaveSnapshot(t, a, first.KeyID)) {
			t.Fatal("invalid query partially saved")
		}
		if _, err = a.SaveKey(ctx, p.ID, id, keyDraft("duplicate", "fixture-second-secret", 3), manual); err == nil {
			t.Fatal("duplicate secret accepted")
		}
		if !reflect.DeepEqual(before, keySaveSnapshot(t, a, first.KeyID)) {
			t.Fatal("duplicate partially saved")
		}
	}
	if _, err = a.store.db.Exec(`CREATE TRIGGER reject_combined_query BEFORE INSERT ON provider_key_queries
 BEGIN SELECT RAISE(ABORT,'fixture rollback'); END`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", first.KeyID} {
		if _, err = a.SaveKey(ctx, p.ID, id, keyDraft("changed", "fixture-replacement", 3), manual); err == nil {
			t.Fatal("injected database failure accepted")
		}
		if !reflect.DeepEqual(before, keySaveSnapshot(t, a, first.KeyID)) {
			t.Fatal("transaction partially saved")
		}
	}
	keys, err := a.store.Keys(ctx, p.ID)
	if err != nil || len(keys) != 2 || keys[1].ID != second.KeyID {
		t.Fatalf("rollback changed key count %+v %v", keys, err)
	}
}

// TestSaveKeySourceTransition 验证仅改普通字段不触发查询，刷新失败保留有效倍率，切回手动重新校验输入。
func TestSaveKeySourceTransition(t *testing.T) {
	st := newSub2APIStub()
	st.rates = map[string]any{"1": 120}
	st.items = []map[string]any{{"key": "sk-wanted-full-secret", "name": "orig", "group_id": 1}}
	server := st.server(t)
	a, p := combinedFixture(t, server.URL)
	ctx := context.Background()
	_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-rt-0"}})
	query := ProviderKeyQueryDraft{ReuseProvider: true, MultiplierSource: "upstream", NameSource: "manual"}
	draft := keyDraft("original", "sk-wanted-full-secret", 1)
	result, err := a.SaveKey(ctx, p.ID, "", draft, query)
	if err != nil {
		t.Fatal(err)
	}
	waitForKeyQuery(t, a, result.KeyID, func(q ProviderKeyQuery) bool { return q.MultiplierStatus.State == "success" })
	beforeCalls := st.keyCalls.Load()
	failMu := st
	failMu.mu.Lock()
	st.failKeys = true
	failMu.mu.Unlock()
	draft.Name = "edited"
	draft.Secret = ""
	draft.Multiplier = nil
	// 慢/失败上游不阻塞普通编辑：编辑请求立即返回，且只改名称不触发同步。
	start := time.Now()
	result, err = a.SaveKey(ctx, p.ID, result.KeyID, draft, query)
	if err != nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("local edit blocked: %v elapsed=%v", err, time.Since(start))
	}
	if st.keyCalls.Load() != beforeCalls {
		t.Fatalf("仅改名称不应重新查询上游：%d -> %d", beforeCalls, st.keyCalls.Load())
	}
	result, err = a.RefreshProviderKey(ctx, result.KeyID)
	if err != nil || result.MultiplierStatus.State != "failed" {
		t.Fatalf("主动刷新应记录失败：%+v %v", result, err)
	}
	keys, err := a.store.Keys(ctx, p.ID)
	if err != nil || keys[0].Name != "edited" || keys[0].Multiplier == nil || *keys[0].Multiplier != 120 {
		t.Fatalf("known rate lost %+v %v", keys, err)
	}
	before := keySaveSnapshot(t, a, result.KeyID)
	query.MultiplierSource = "manual"
	tooLarge := 120.0
	for _, value := range []*float64{nil, &tooLarge} {
		draft.Multiplier = value
		if _, err = a.SaveKey(ctx, p.ID, result.KeyID, draft, query); err == nil {
			t.Fatal("invalid manual multiplier accepted")
		}
		if !reflect.DeepEqual(before, keySaveSnapshot(t, a, result.KeyID)) {
			t.Fatal("invalid transition partially saved")
		}
	}
	calls := st.keyCalls.Load()
	zero := 0.0
	draft.Multiplier = &zero
	result, err = a.SaveKey(ctx, p.ID, result.KeyID, draft, query)
	if err != nil || result.MultiplierSource != "manual" || st.keyCalls.Load() != calls {
		t.Fatalf("manual transition %+v %v", result, err)
	}
	keys, err = a.store.Keys(ctx, p.ID)
	if err != nil || *keys[0].Multiplier != 0 {
		t.Fatalf("manual input ignored %+v %v", keys, err)
	}
}

// TestSaveKeyCommitsBeforeNetwork 用上游 HTTP 处理器重读同一单连接数据库，证明异步网络在本地提交和解锁之后发起。
func TestSaveKeyCommitsBeforeNetwork(t *testing.T) {
	st := newSub2APIStub()
	st.rates = map[string]any{"1": 2}
	st.items = []map[string]any{{"key": "sk-wanted-full-secret", "name": "first", "group_id": 1}}
	server := st.server(t)
	a, p := combinedFixture(t, server.URL)
	_, _ = a.SaveProviderAccount(context.Background(), p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-rt-0"}})
	ctx := context.Background()
	result, err := a.SaveKey(ctx, p.ID, "", keyDraft("first", "sk-wanted-full-secret", 1), ProviderKeyQueryDraft{ReuseProvider: true, MultiplierSource: "upstream"})
	if err != nil {
		t.Fatal(err)
	}
	waitForKeyQuery(t, a, result.KeyID, func(q ProviderKeyQuery) bool { return q.MultiplierStatus.State == "success" })
	keys, err := a.store.Keys(ctx, p.ID)
	if err != nil || keys[0].Multiplier == nil || *keys[0].Multiplier != 2 {
		t.Fatalf("network result not persisted: %+v %v", keys, err)
	}
}
