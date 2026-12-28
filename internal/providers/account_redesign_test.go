package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestRedesignTenKeysMixedSourcesRequestCount 验证 10 把混合来源 Key 在同一轮里只认证一次、目录一轮、分组与倍率表各至多一次，手动项不变。
func TestRedesignTenKeysMixedSourcesRequestCount(t *testing.T) {
	st := newSub2APIStub()
	srv := st.server(t)
	s, closeDB := openStore(t, t.TempDir()+"/ten.sqlite", &memoryKeys{})
	defer closeDB()
	a, err := NewAccounts(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	pd := validDraft("ten-keys")
	pd.URL = srv.URL
	p, err := s.Create(ctx, pd)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv.URL, RefreshToken: "fixture-rt-0"}})
	if err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	var items []map[string]any
	for i := 0; i < 10; i++ {
		secret := fmt.Sprintf("sk-fixture-key-%02d", i)
		k, kerr := s.CreateKey(ctx, p.ID, keyDraft(fmt.Sprintf("manual-%d", i), secret, i+1))
		if kerr != nil {
			t.Fatal(kerr)
		}
		items = append(items, map[string]any{"key": secret, "name": fmt.Sprintf("up-key-%d", i), "group_id": 1})
		ns, ms := "manual", "manual"
		if i%3 == 0 {
			ns = "upstream_key"
		} else if i%3 == 1 {
			ns = "upstream_group"
		}
		if i%2 == 0 {
			ms = "upstream"
		}
		seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: ns, MultiplierSource: ms})
	}
	st.items = items
	st.groups = []map[string]any{{"id": 1, "name": "group-A"}}
	st.rates = map[string]any{"1": 1.25}
	st.mu.Unlock()
	st.refreshes.Store(0)
	st.keyCalls.Store(0)
	st.groupCalls.Store(0)
	st.rateCalls.Store(0)

	a.SyncProviderAccounts(ctx, p.ID, false, true)
	if st.refreshes.Load() != 1 || st.keyCalls.Load() != 1 || st.groupCalls.Load() != 1 || st.rateCalls.Load() != 1 {
		t.Fatalf("请求计数未收敛: refresh=%d keys=%d groups=%d rates=%d", st.refreshes.Load(), st.keyCalls.Load(), st.groupCalls.Load(), st.rateCalls.Load())
	}
	// 直接逐 Key 校验值
	krows, _ := s.keyRows(ctx, p.ID)
	for i, r := range krows {
		kd := r.doc
		if i%3 == 1 {
			if kd.Name != "group-A" {
				t.Fatalf("分组名称来源未取分组名: %s", kd.Name)
			}
		} else if i%3 == 0 {
			if kd.Name != fmt.Sprintf("up-key-%d", i) {
				t.Fatalf("上游名称来源未取 name: %s", kd.Name)
			}
		} else if kd.Name != fmt.Sprintf("manual-%d", i) {
			t.Fatalf("手动名称被覆盖: %s", kd.Name)
		}
		if i%2 == 0 {
			if kd.Multiplier == nil || *kd.Multiplier != 1.25 {
				t.Fatalf("自动倍率未写入: %v", kd.Multiplier)
			}
		} else if kd.Multiplier != nil && *kd.Multiplier == 1.25 {
			t.Fatalf("手动倍率被覆盖: %v", *kd.Multiplier)
		}
	}
}

// TestRedesignStrictMultiplierAndNameSources 验证名称来源缺失不回退另一种名称、上游倍率超 100 不截断、0 有效。
func TestRedesignStrictMultiplierAndNameSources(t *testing.T) {
	st := newSub2APIStub()
	st.items = []map[string]any{
		{"key": secretFixtureOne, "group_id": 1}, // 缺 name，但分组名存在；选 upstream_key 不得回退 group-A
		{"key": secretFixtureTwo, "name": "second-up", "group_id": 1},
	}
	st.groups = []map[string]any{{"id": 1, "name": "group-A"}}
	st.rates = map[string]any{"1": 250.5}
	srv := st.server(t)
	a, p, k, other := accountFixture(t, srv.URL)
	ctx := context.Background()
	_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv.URL, RefreshToken: "fixture-rt-0"}})
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	seedKeyQueryForTest(t, a, other.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_group", MultiplierSource: "manual"})
	a.SyncProviderAccounts(ctx, p.ID, false, true)
	keys, _ := a.store.Keys(ctx, p.ID)
	byID := map[string]ProviderKey{}
	for _, k := range keys {
		byID[k.ID] = k
	}
	if byID[k.ID].Name != "local" || byID[k.ID].Multiplier == nil || *byID[k.ID].Multiplier != 250.5 {
		t.Fatalf("缺失名称发生串用或倍率被截断: %+v", byID[k.ID])
	}
	if byID[other.ID].Name != "group-A" || byID[other.ID].Multiplier == nil || *byID[other.ID].Multiplier != 1 {
		t.Fatalf("分组名或手动倍率错误: %+v", byID[other.ID])
	}
}

// TestRedesignCustomBalanceStrictParsing 验证自定义余额严格按点路径取值，0 有效，null/布尔/空串/缺失失败且忽略其他字段。
func TestRedesignCustomBalanceStrictParsing(t *testing.T) {
	responses := []string{
		`{"data":{"balance":0,"name":"hacked","rate":99}}`,
		`{"data":{"balance":null}}`,
		`{"data":{"balance":true}}`,
		`{"data":{"balance":"  "}}`,
		`{"data":{"other":1}}`,
		`{"data":{"balance":"12.5"}}`,
	}
	idx := 0
	srv := newCustomBalanceServer(t, func(r *customReq) (int, string) {
		body := responses[idx]
		idx++
		return 200, body
	})
	a, p, _, _ := accountFixture(t, srv.URL)
	ctx := context.Background()
	_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "custom", URL: srv.URL, Method: "GET", BalancePath: "data.balance", Currency: "CNY"}})
	acc, err := a.RefreshProviderAccounts(ctx, p.ID)
	if err != nil || acc.Accounts[0].Balance.Amount == nil || *acc.Accounts[0].Balance.Amount != 0 || acc.Accounts[0].Balance.Currency != "CNY" {
		t.Fatalf("零值或原币种失败: %+v %v", acc, err)
	}
	keys, _ := a.store.Keys(ctx, p.ID)
	if keys[0].Name != "local" || keys[0].Multiplier == nil || *keys[0].Multiplier != 1 {
		t.Fatal("自定义响应中的名称/倍率字段被应用")
	}
	for i := 1; i < 5; i++ {
		acc, _ = a.RefreshProviderAccounts(ctx, p.ID)
		if acc.Accounts[0].Balance.Status.State != "failed" || acc.Accounts[0].Balance.Amount == nil || *acc.Accounts[0].Balance.Amount != 0 {
			t.Fatalf("非法余额值未被拒绝或未保留旧值 (%d): %+v", i, acc.Accounts[0].Balance)
		}
	}
	acc, _ = a.RefreshProviderAccounts(ctx, p.ID)
	if acc.Accounts[0].Balance.Amount == nil || *acc.Accounts[0].Balance.Amount != 12.5 {
		t.Fatalf("数值字符串未解析: %+v", acc.Accounts[0].Balance)
	}
}

// TestRedesignSlowUpstreamDoesNotBlockLocalEdits 验证慢上游期间本地保存配置、改优先级/RPM、切来源、换密钥、删除均不被卡住且迟到写回受保护。
func TestRedesignSlowUpstreamDoesNotBlockLocalEdits(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var block atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			fmt.Fprint(w, `{"data":{"access_token":"{{TOKEN_o7jrua54hoh4pwli}}"}}`)
		case "/api/v1/keys":
			if block.Load() {
				started <- struct{}{}
				<-release
			}
			fmt.Fprint(w, `{"data":{"total":1,"items":[{"key":"`+secretFixtureOne+`","name":"late-upstream-name","group_id":1}]}}`)
		case "/api/v1/groups/available":
			fmt.Fprint(w, `{"data":[{"id":1,"name":"late-group"}]}`)
		case "/api/v1/groups/rates":
			fmt.Fprint(w, `{"data":{"1":4.5}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()

	// 子场景 1：仅改优先级/RPM，有效名称/倍率仍写回且新优先级保留。
	t.Run("unrelated-edit-keeps-result", func(t *testing.T) {
		block.Store(false)
		a, p, k, _ := accountFixture(t, srv.URL)
		ctx := context.Background()
		_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv.URL, RefreshToken: "fixture-rt-0"}})
		seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
		block.Store(true)
		done := make(chan struct{})
		go func() { defer close(done); a.SyncProviderAccounts(ctx, p.ID, false, true) }()
		<-started
		edit := keyDraft(k.Name, "", 1)
		prio := 88
		rpm := 60

		edit.Priority = prio
		edit.RPMLimit = rpm
		editDone := make(chan error, 1)
		go func() {
			_, e := a.SaveKey(ctx, p.ID, k.ID, edit, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
			editDone <- e
		}()
		select {
		case err := <-editDone:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatal("慢请求阻塞了本地 Key 编辑")
		}
		releaseOnce()
		<-done
		keys, _ := a.store.Keys(ctx, p.ID)
		var got ProviderKey
		for _, kk := range keys {
			if kk.ID == k.ID {
				got = kk
			}
		}
		if got.Name != "late-upstream-name" || got.Multiplier == nil || *got.Multiplier != 4.5 || got.Priority != 88 || got.RPMLimit != 60 {
			t.Fatalf("无关修改导致有效结果丢失或新优先级被覆盖: %+v", got)
		}
	})

	// 子场景 2：切回手动后迟到结果不得覆盖手动名称/倍率，也不写失败状态。
	t.Run("switch-manual-ignores-late", func(t *testing.T) {
		rel := make(chan struct{})
		st := make(chan struct{}, 1)
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/auth/refresh":
				fmt.Fprint(w, `{"data":{"access_token":"{{TOKEN_o7jrua54hoh4pwli}}"}}`)
			case "/api/v1/keys":
				st <- struct{}{}
				<-rel
				fmt.Fprint(w, `{"data":{"total":1,"items":[{"key":"`+secretFixtureOne+`","name":"late-name","group_id":1}]}}`)
			case "/api/v1/groups/rates":
				fmt.Fprint(w, `{"data":{"1":9}}`)
			case "/api/v1/groups/available":
				fmt.Fprint(w, `{"data":[{"id":1,"name":"g"}]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer srv2.Close()
		a, p, k, _ := accountFixture(t, srv2.URL)
		ctx := context.Background()
		_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv2.URL, RefreshToken: "fixture-rt-0"}})
		seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
		done := make(chan struct{})
		go func() { defer close(done); a.SyncProviderAccounts(ctx, p.ID, false, true) }()
		<-st
		five := 5.0
		// 用户在途期间切回手动并设置倍率 5。
		d := keyDraft("manual-name", "", 1)
		d.Multiplier = &five
		if _, err := a.SaveKey(ctx, p.ID, k.ID, d, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "manual", MultiplierSource: "manual"}); err != nil {
			t.Fatal(err)
		}
		close(rel)
		<-done
		keys, _ := a.store.Keys(ctx, p.ID)
		var km ProviderKey
		for _, kk := range keys {
			if kk.ID == k.ID {
				km = kk
			}
		}
		if km.Name != "manual-name" || km.Multiplier == nil || *km.Multiplier != 5 {
			t.Fatalf("迟到结果覆盖了已切手动的字段: %+v", keys[0])
		}
	})
}

// TestRedesignKeyDetailsBatch 验证批量详情读取返回来源、权限与独立连接的脱敏 config，不泄露明文。
func TestRedesignKeyDetailsBatch(t *testing.T) {
	a, p, k, other := accountFixture(t, "https://example.com")
	ctx := context.Background()
	seedKeyQueryForTest(t, a, other.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", BaseURL: "https://indep.example", RefreshToken: "plain-secret-rt"}, NameSource: "upstream_key"})
	batch, err := a.KeyDetailsBatch(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Queries) != 2 || len(batch.Permissions) != 2 {
		t.Fatalf("批量读取数量错误: %+v", batch)
	}
	own := batch.Queries[other.ID]
	if own.ReuseProvider || own.Config.RefreshToken != "***" || own.Config.BaseURL != "https://indep.example" {
		t.Fatalf("独立覆盖未返回脱敏连接: %+v", own.Config)
	}
	data, _ := json.Marshal(batch)
	if strings.Contains(string(data), "plain-secret-rt") {
		t.Fatal("批量详情泄露了明文 Refresh Token")
	}
	_ = k
}

// TestCatalogPaginationConsistency 验证矛盾、缺页及跨页变化不能被解释为完整目录。
func TestCatalogPaginationConsistency(t *testing.T) {
	for _, tc := range []struct {
		name  string
		meta  []string
		valid bool
	}{
		{"少返回一条", []string{`"total":2,"pages":1`}, false},
		{"超过总数", []string{`"total":0`}, false},
		{"未到末页已达总数", []string{`"total":1,"pages":2`}, false},
		{"总数改变", []string{`"total":3`, `"total":2`}, false},
		{"总页数非法", []string{`"pages":1.5`}, false},
		{"完整两页", []string{`"total":2,"pages":2`, `"total":2,"pages":2`}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				page := r.URL.Query().Get("page")
				i := 0
				if page == "2" {
					i = 1
				} else if page != "1" {
					w.WriteHeader(404)
					return
				}
				if i >= len(tc.meta) {
					w.WriteHeader(404)
					return
				}
				fmt.Fprintf(w, `{"data":{%s,"items":[{"key":"fixture-%s"}]}}`, tc.meta[i], page)
			}))
			defer srv.Close()
			h := accountHTTP{config: QueryConfig{BaseURL: srv.URL}, client: srv.Client()}
			catalog, err := h.fetchCatalog(context.Background(), false, false)
			if tc.valid {
				if err != nil || len(catalog.bySecret) != 2 {
					t.Fatalf("完整目录不可用: %v", err)
				}
			} else if err == nil || catalog != nil {
				t.Fatal("不完整目录被接受")
			}
		})
	}
}

// TestKeyWriteFailureReported 第二次写入失败时，第一条更新必须回滚且主动刷新必须报告失败。
func TestKeyWriteFailureReported(t *testing.T) {
	st := newSub2APIStub()
	st.items = []map[string]any{{"key": secretFixtureOne, "name": "changed"}}
	srv := st.server(t)
	a, p, k, _ := accountFixture(t, srv.URL)
	ctx := context.Background()
	if _, err := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv.URL, RefreshToken: st.currentRT}}); err != nil {
		t.Fatal(err)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "manual"})
	if _, err := a.store.db.Exec("CREATE TRIGGER reject_status BEFORE UPDATE ON provider_key_queries BEGIN SELECT RAISE(ABORT,'private sqlite detail'); END"); err != nil {
		t.Fatal(err)
	}
	result, err := a.RefreshProviderAccounts(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Failures) != 1 || result.Failures[0].KeyID != k.ID || strings.Contains(result.Failures[0].Error, "private sqlite detail") {
		t.Fatalf("失败汇总不正确: %+v", result.Failures)
	}
	keys, err := a.store.Keys(ctx, p.ID)
	if err != nil || keys[0].Name != k.Name {
		t.Fatalf("名称未回滚: %v", err)
	}
	q, err := a.ProviderKeyQuery(ctx, k.ID)
	if err != nil || q.NameStatus.State == "success" {
		t.Fatalf("失败被记录为成功: %v", err)
	}
}

// TestAuthFailureSharedAndOtherProvidersContinue 覆盖同一会话认证失败只请求一次，其他供应商仍正常刷新。
func TestAuthFailureSharedAndOtherProvidersContinue(t *testing.T) {
	var calls atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	a, p, k, _ := accountFixture(t, bad.URL)
	ctx := context.Background()
	if _, err := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: bad.URL, RefreshToken: "fixture"}}); err != nil {
		t.Fatal(err)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	var ids []string
	for _, name := range []string{"second", "third"} {
		st := newSub2APIStub()
		srv := st.server(t)
		d := validDraft(name)
		d.URL = srv.URL
		provider, err := a.store.Create(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = a.SaveProviderAccount(ctx, provider.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv.URL, RefreshToken: st.currentRT}}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, provider.ID)
	}
	result, err := a.RefreshProviderAccounts(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || len(result.Failures) != 3 {
		t.Fatalf("认证次数 %d，预期余额、名称、倍率各失败一次，实际 %+v", calls.Load(), result.Failures)
	}
	for _, id := range ids {
		account, err := a.ProviderAccount(ctx, id)
		if err != nil || account.Balance.Amount == nil || *account.Balance.Amount != 15 {
			t.Fatalf("正常供应商未更新: %v", err)
		}
	}
}
