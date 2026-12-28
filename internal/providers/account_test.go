package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/settings"
)

// accountFixture 建立真实 SQLite 和两个独立 Key，使用内存主密钥替代系统钥匙串。
func accountFixture(t *testing.T, base string) (*Accounts, Provider, ProviderKey, ProviderKey) {
	t.Helper()
	s, closeDB := openStore(t, filepath.Join(t.TempDir(), "accounts.sqlite"), &memoryKeys{})
	t.Cleanup(closeDB)
	a, e := NewAccounts(s, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Close)
	d := validDraft("account")
	d.URL = base
	p, e := s.Create(context.Background(), d)
	if e != nil {
		t.Fatal(e)
	}
	k, e := s.CreateKey(context.Background(), p.ID, keyDraft("local", "sk-wanted-full-secret", 1))
	if e != nil {
		t.Fatal(e)
	}
	other, e := s.CreateKey(context.Background(), p.ID, keyDraft("manual", "sk-other-full-secret", 2))
	if e != nil {
		t.Fatal(e)
	}
	return a, p, k, other
}

// TestAccountCustomPersistence 验证自定义余额真实 HTTP、原币种、有效零、失败保留、掩码、加密落盘与重开持久化。
func TestAccountCustomPersistence(t *testing.T) {
	ctx := context.Background()
	var fail atomic.Bool
	var authOK atomic.Bool
	server := newCustomBalanceServer(t, func(r *customReq) (int, string) {
		authOK.Store(r.auth == "Bearer custom-query-secret")
		if fail.Load() {
			return 200, `{"isValid":false}`
		}
		return 200, `{"data":{"balance":0}}`
	})
	path := filepath.Join(t.TempDir(), "vela.sqlite")
	keys := &memoryKeys{}
	s, closeDB := openStore(t, path, keys)
	a, e := NewAccounts(s, nil)
	if e != nil {
		t.Fatal(e)
	}
	d := validDraft("usage")
	d.URL = server.URL
	p, e := s.Create(ctx, d)
	if e != nil {
		t.Fatal(e)
	}
	draft := ProviderAccountDraft{Config: QueryConfig{Mode: "custom", Method: "GET", URL: server.URL, Headers: `{"Authorization":"Bearer custom-query-secret"}`, BalancePath: "data.balance", Currency: "CNY"}}
	result, e := saveAndRefreshProviderAccount(a, ctx, p.ID, draft)
	if e != nil {
		t.Fatal(e)
	}
	if !authOK.Load() || result.Balance.Amount == nil || *result.Balance.Amount != 0 || result.Balance.Currency != "CNY" || result.Config.Headers != "***" {
		t.Fatalf("unexpected result: %+v", result)
	}
	fail.Store(true)
	draft.Config.Headers = "" // 留空保留原认证
	result, e = saveAndRefreshProviderAccount(a, ctx, p.ID, draft)
	if e != nil {
		t.Fatal(e)
	}
	if result.Balance.Status.State != "failed" || result.Balance.Amount == nil || *result.Balance.Amount != 0 || result.Balance.Status.LastSuccess.IsZero() {
		t.Fatalf("failure lost last value: %+v", result)
	}
	closeDB()
	disk, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(disk), "custom-query-secret") {
		t.Fatal("plaintext credential persisted")
	}
	s, closeDB = openStore(t, path, keys)
	defer closeDB()
	a, e = NewAccounts(s, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	result, e = a.ProviderAccount(ctx, p.ID)
	if e != nil || result.Balance.Status.State != "failed" || result.Config.Headers != "***" {
		t.Fatalf("reopen: %+v %v", result, e)
	}
	if e = s.Delete(ctx, p.ID); e != nil {
		t.Fatal(e)
	}
	var count int
	if e = s.db.QueryRow("SELECT COUNT(*) FROM provider_accounts").Scan(&count); e != nil || count != 0 {
		t.Fatalf("cascade %d %v", count, e)
	}
}

// TestAccountCustomIsolation 验证自定义响应忽略名称/倍率字段、禁止独立自定义覆盖；Sub2API 独立覆盖允许部分字段独立成败。
func TestAccountCustomIsolation(t *testing.T) {
	ctx := context.Background()
	customSrv := newCustomBalanceServer(t, func(r *customReq) (int, string) {
		return 200, `{"data":{"name":"should-ignore","rate":99,"group":"ignore","balance":5}}`
	})
	a, p, k, other := accountFixture(t, customSrv.URL)
	config := QueryConfig{Mode: "custom", Method: "POST", URL: customSrv.URL, Headers: `{"X-Secret":"custom-secret-1"}`, Body: `{"token":"custom-body-secret"}`, BalancePath: "data.balance"}
	account, e := saveAndRefreshProviderAccount(a, ctx, p.ID, ProviderAccountDraft{Config: config})
	if e != nil || account.Balance.Amount == nil || *account.Balance.Amount != 5 || account.Config.Body != "***" {
		t.Fatalf("balance: %+v %v", account, e)
	}
	// 自定义模式下跟随默认连接的自动来源被拒绝；自定义独立覆盖也被拒绝。
	if _, e = a.SaveProviderKeyQuery(ctx, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"}); e == nil {
		t.Fatal("custom default allowed upstream key source")
	}
	if _, e = a.SaveProviderKeyQuery(ctx, k.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "custom", URL: customSrv.URL, BalancePath: "data.balance"}, NameSource: "upstream_key"}); e == nil {
		t.Fatal("custom independent override accepted")
	}
	// 独立 Sub2API 覆盖在默认连接为 custom 时仍允许，且只同步当前 Key。
	st := newSub2APIStub()
	subSrv := st.server(t)
	st.setItems([]map[string]any{
		{"key": "sk-wanted-full-secret", "name": "sub-name", "group_id": 1},
		{"key": "sk-other-full-secret", "name": "other-sub-name", "group_id": 1},
	}, []map[string]any{{"id": 1, "name": "sub-group"}}, map[string]any{"1": 0})
	q, e := a.SaveProviderKeyQuery(ctx, k.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", BaseURL: subSrv.URL, RefreshToken: st.currentRT}, NameSource: "upstream_key", MultiplierSource: "upstream"})
	if e != nil || q.Config.RefreshToken != "***" {
		t.Fatalf("independent sub2api rejected: %+v %v", q, e)
	}
	q = a.RefreshProviderKeySyncForTest(t, k.ID)
	if q.NameStatus.State != "success" || q.MultiplierStatus.State != "success" {
		t.Fatalf("independent sync failed: %+v", q)
	}
	keys, e := a.store.Keys(ctx, p.ID)
	if e != nil || keys[0].Name != "sub-name" || keys[0].Multiplier == nil || *keys[0].Multiplier != 0 || keys[1].Name != "manual" {
		t.Fatalf("keys: %+v %v", keys, e)
	}
	// 上游名称缺失时倍率仍成功，名称保留旧值并记录失败。
	st.setItems([]map[string]any{
		{"key": "sk-wanted-full-secret", "group_id": 1},
	}, []map[string]any{{"id": 1, "name": "sub-group"}}, map[string]any{"1": 2})
	q = a.RefreshProviderKeySyncForTest(t, k.ID)
	if q.NameStatus.State != "failed" || q.MultiplierStatus.State != "success" {
		t.Fatalf("partial: %+v", q)
	}
	keys, _ = a.store.Keys(ctx, p.ID)
	if keys[0].Name != "sub-name" || *keys[0].Multiplier != 2 {
		t.Fatalf("preservation: %+v", keys)
	}
	_ = other
}

// RefreshProviderKeySyncForTest 同步执行当前 Key 查询便于断言确定性结果。
func (a *Accounts) RefreshProviderKeySyncForTest(t *testing.T, id string) ProviderKeyQuery {
	t.Helper()
	q, err := a.RefreshProviderKey(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// TestAccountSub2APIRotation 验证完整 Key 匹配、专属零倍率、分组名称来源、订阅失败不抹余额及令牌轮换。
func TestAccountSub2APIRotation(t *testing.T) {
	ctx := context.Background()
	st := newSub2APIStub()
	st.rotatedRT = "fixture-rotated-rt-1"
	st.groups = []map[string]any{{"id": 1, "name": "remote-group"}}
	st.rates = map[string]any{"1": 0}
	st.items = []map[string]any{
		{"key": "sk-wanted-full-secret", "name": "remote-key", "group_id": 1},
		{"key": "sk-other-full-secret", "name": "same-group", "group_id": 1},
	}
	st.subFail = true
	server := st.server(t)
	a, p, k, _ := accountFixture(t, server.URL)
	if _, e := saveAndRefreshProviderAccount(a, ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "fixture-rt-0"}}); e != nil {
		t.Fatal(e)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_group", MultiplierSource: "upstream"})
	q := a.RefreshProviderKeySyncForTest(t, k.ID)
	if q.NameStatus.State != "success" || q.MultiplierStatus.State != "success" {
		t.Fatalf("sync %+v", q)
	}
	st.refreshes.Store(0)
	result, e := a.RefreshProviderAccounts(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	b := result.Accounts[0].Balance
	if b.Amount == nil || *b.Amount != 15 || b.Cash == nil || *b.Cash != 12 || b.Points == nil || *b.Points != 3 || b.SubscriptionStatus.State != "failed" || st.refreshes.Load() != 1 {
		t.Fatalf("balance/auth %+v calls=%d", b, st.refreshes.Load())
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, "fixture-rotated-rt-1")
	st.setItems([]map[string]any{
		{"key": "sk-wanted-full-secret", "name": "duplicate", "group_id": 1},
		{"key": "sk-wanted-full-secret", "group_id": 1},
	}, st.groups, st.rates)
	q = a.RefreshProviderKeySyncForTest(t, k.ID)
	if q.NameStatus.State != "failed" {
		t.Fatalf("duplicate %+v", q)
	}
	keys, e := a.store.Keys(ctx, p.ID)
	if e != nil || keys[0].Name != "remote-group" || *keys[0].Multiplier != 0 {
		t.Fatalf("duplicate changed values %+v %v", keys, e)
	}
}

// TestAccountRemovedModesRejected 验证已移除的接入方式在账户与 Key 独立配置入口均被拒绝。
func TestAccountRemovedModesRejected(t *testing.T) {
	a, p, k, _ := accountFixture(t, "https://example.com")
	ctx := context.Background()
	for _, mode := range []string{"newapi", "usage_api", "unknown"} {
		if _, e := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: mode}}); e == nil {
			t.Fatalf("mode %s accepted", mode)
		}
		if _, e := a.SaveProviderKeyQuery(ctx, k.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: mode}}); e == nil {
			t.Fatalf("key override mode %s accepted", mode)
		}
	}
}

// TestAccountStaleKeyResult 用真实在途 HTTP 证明替换调用密钥后旧结果不写回且网络未占用 Store 锁。
func TestAccountStaleKeyResult(t *testing.T) {
	ctx := context.Background()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var block atomic.Bool
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			fmt.Fprint(w, `{"data":{"access_token":"{{TOKEN_jutuyin6xryyryfg}}","refresh_token":"fixture-rt-0"}}`)
		case "/api/v1/keys":
			calls.Add(1)
			if block.Load() {
				started <- struct{}{}
				<-release
			}
			rate := 3
			if block.Load() {
				rate = 9
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"total": 1, "items": []any{map[string]any{"key": kSecretForTest(), "name": "upstream-name", "group_id": 1}}, "extra": rate}})
		case "/api/v1/groups/available":
			fmt.Fprint(w, `{"data":[{"id":1,"name":"g","rate_multiplier":9}]}`)
		case "/api/v1/groups/rates":
			if block.Load() {
				fmt.Fprint(w, `{"data":{"1":9}}`)
			} else {
				fmt.Fprint(w, `{"data":{"1":3}}`)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a, p, k, _ := accountFixture(t, server.URL)
	_, e := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "fixture-rt-0"}})
	if e != nil {
		t.Fatal(e)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	// 先确认初始可同步一次，再阻塞下一轮。
	first := a.RefreshProviderKeySyncForTest(t, k.ID)
	if first.NameStatus.State != "success" {
		t.Fatalf("initial sync: %+v", first)
	}
	block.Store(true)
	done := make(chan error, 1)
	go func() { _, e := a.RefreshProviderKey(ctx, k.ID); done <- e }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no HTTP request")
	}
	update := keyDraft("replacement", "fixture-key-replacement", 1)
	updated := make(chan error, 1)
	go func() { _, e := a.store.UpdateKey(ctx, k.ID, update); updated <- e }()
	select {
	case e := <-updated:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("network held Store lock")
	}
	close(release)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	keys, e := a.store.Keys(ctx, p.ID)
	if e != nil || keys[0].Name != "replacement" || keys[0].Multiplier == nil || *keys[0].Multiplier != 3 {
		t.Fatalf("stale overwrote name=%s", keys[0].Name)
	}
	_ = p
}

// TestAccountRunCancellation 验证退出取消后台任务且关闭定时不发请求。
func TestAccountRunCancellation(t *testing.T) {
	a, _, _, _ := accountFixture(t, "https://example.com")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := a.Run(ctx, func(context.Context) (settings.AccountRefresh, error) { return settings.DefaultAccountRefresh(), nil }); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

// TestAccountMasterKeyLoss 验证只有账户密文而没有调用 Key 时，丢失主密钥也不能生成新密钥或改写旧数据。
func TestAccountMasterKeyLoss(t *testing.T) {
	ctx := context.Background()
	server := newCustomBalanceServer(t, func(r *customReq) (int, string) { return 200, `{"balance":1}` })
	path := filepath.Join(t.TempDir(), "missing.sqlite")
	keys := &memoryKeys{}
	s, closeDB := openStore(t, path, keys)
	a, e := NewAccounts(s, nil)
	if e != nil {
		t.Fatal(e)
	}
	d := validDraft("only-account")
	d.URL = server.URL
	p, e := s.Create(ctx, d)
	if e != nil {
		t.Fatal(e)
	}
	draft := ProviderAccountDraft{Config: QueryConfig{Mode: "custom", URL: server.URL, Method: "GET", Headers: `{"Authorization":"secret-value"}`, BalancePath: "balance"}}
	if _, e = saveAndRefreshProviderAccount(a, ctx, p.ID, draft); e != nil {
		t.Fatal(e)
	}
	var before []byte
	if e = s.db.QueryRow("SELECT secret FROM provider_accounts WHERE provider_id=?", p.ID).Scan(&before); e != nil {
		t.Fatal(e)
	}
	closeDB()
	missing := &memoryKeys{}
	s, closeDB = openStore(t, path, missing)
	defer closeDB()
	a, e = NewAccounts(s, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	if _, e = a.ProviderAccount(ctx, p.ID); e == nil {
		t.Fatal("missing master key accepted")
	}
	if _, e = saveAndRefreshProviderAccount(a, ctx, p.ID, draft); e == nil {
		t.Fatal("lost credential replaced")
	}
	if _, e = s.CreateKey(ctx, p.ID, keyDraft("cannot-seal", "fixture-new-secret", 1)); e == nil {
		t.Fatal("generated new master key despite account ciphertext")
	}
	if missing.saves != 0 {
		t.Fatal("replacement master key created")
	}
	var after []byte
	if e = s.db.QueryRow("SELECT secret FROM provider_accounts WHERE provider_id=?", p.ID).Scan(&after); e != nil || string(before) != string(after) {
		t.Fatal("ciphertext changed", e)
	}
}

// TestAccountProxyChoice 通过实际 HTTP 代理证明余额与 Key 会话按各自出口区分，直连 Key 不走全局代理。
func TestAccountProxyChoice(t *testing.T) {
	ctx := context.Background()
	var proxied atomic.Int32
	st := newSub2APIStub()
	st.items = []map[string]any{{"key": "sk-wanted-full-secret", "name": "from-proxy", "group_id": 1}}
	upstream := st.server(t)
	// Go http.Transport 对 HTTP 目标使用 absolute-form 请求代理，httptest 服务器可直接处理并返回响应。
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		req, err := http.NewRequest(r.Method, upstream.URL+r.URL.RequestURI(), nil)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		for k, vs := range r.Header {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()
	a, p, k, _ := accountFixture(t, upstream.URL)
	a.globalProxy = func(context.Context) (bool, string, error) { return true, proxySrv.URL, nil }
	if _, e := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "fixture-rt-0"}}); e != nil {
		t.Fatal(e)
	}
	a.SyncProviderAccounts(ctx, p.ID, true, false)
	if proxied.Load() == 0 {
		t.Fatal("balance did not use global proxy")
	}
	beforeProxy := proxied.Load()
	// 直连 Key 独立覆盖：即使全局代理开启也不走代理。
	proxied.Store(0)
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", BaseURL: upstream.URL, RefreshToken: "fixture-rt-0"}, MultiplierSource: "manual", NameSource: "upstream_key"})
	kd := keyDraft(k.Name, "", 1)
	kd.Proxy = ProxyChoice{Mode: ProxyDirect}
	if _, e := a.store.UpdateKey(ctx, k.ID, kd); e != nil {
		t.Fatal(e)
	}
	q := a.RefreshProviderKeySyncForTest(t, k.ID)
	if q.NameStatus.State != "success" || proxied.Load() != 0 || beforeProxy == 0 {
		t.Fatalf("direct key used proxy: %+v proxied=%d", q, proxied.Load())
	}
}

// TestAccountIncompletePagination 验证看到一次匹配但分页未读完时拒绝更新，首次失败的 nil 倍率保持未知。
func TestAccountIncompletePagination(t *testing.T) {
	ctx := context.Background()
	pageCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			fmt.Fprint(w, `{"data":{"access_token":"{{TOKEN_x2ru4eg2ne7q46ye}}","refresh_token":"fixture-rt-0"}}`)
		case "/api/v1/keys":
			pageCalls++
			if pageCalls%2 == 1 {
				fmt.Fprint(w, `{"data":{"total":200,"items":[{"key":"sk-wanted-full-secret","name":"unsafe","group_id":1}]}}`)
			} else {
				fmt.Fprint(w, `{"data":{"total":200,"items":[]}}`)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a, p, k, _ := accountFixture(t, server.URL)
	_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "fixture-rt-0"}})
	if _, e := a.store.db.Exec("UPDATE provider_keys SET document=json_set(document,'$.multiplier',NULL) WHERE id=?", k.ID); e != nil {
		t.Fatal(e)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	q := a.RefreshProviderKeySyncForTest(t, k.ID)
	if q.NameStatus.State != "failed" || q.MultiplierStatus.State != "failed" {
		t.Fatalf("incomplete %+v", q)
	}
	keys, e := a.store.Keys(ctx, p.ID)
	if e != nil || keys[0].Name != k.Name || keys[0].Multiplier != nil {
		t.Fatalf("first failure changed key %+v %v", keys, e)
	}
	persisted, e := a.ProviderKeyQuery(ctx, k.ID)
	if e != nil || persisted.MultiplierSource != "upstream" {
		t.Fatalf("source lost %+v %v", persisted, e)
	}
}

// TestAccountStaleConnectionRotation 验证查询期间修改认证后，旧余额和旧轮换令牌均不能覆盖新连接。
func TestAccountStaleConnectionRotation(t *testing.T) {
	ctx := context.Background()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var block atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			if block.Load() {
				started <- struct{}{}
				<-release
			}
			fmt.Fprint(w, `{"data":{"access_token":"access-stale","refresh_token":"rt-rotated"}}`)
		case "/api/v1/auth/me":
			fmt.Fprint(w, `{"data":{"balance":99}}`)
		case "/api/v1/subscriptions/summary":
			fmt.Fprint(w, `{"data":{"subscriptions":[]}}`)
		}
	}))
	defer server.Close()
	a, p, _, _ := accountFixture(t, server.URL)
	if _, e := saveAndRefreshProviderAccount(a, ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "old-rt"}}); e != nil {
		t.Fatal(e)
	}
	block.Store(true)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = a.RefreshProviderAccounts(ctx, p.ID) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no auth request")
	}
	a.store.mu.Lock()
	e := a.writeAccount(ctx, "provider_accounts", p.ID, QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "user-new-rt"}, ProviderAccount{ProviderID: p.ID}, "changed-generation")
	a.store.mu.Unlock()
	if e != nil {
		close(release)
		t.Fatal(e)
	}
	close(release)
	<-done
	requireRotationToken(t, a, "provider_accounts", p.ID, "user-new-rt")
	result, e := a.ProviderAccount(ctx, p.ID)
	if e != nil || result.Balance.Amount != nil {
		t.Fatalf("stale balance wrote back %+v %v", result, e)
	}
}

// TestAccountCustomGET 验证 GET 查询参数认证掩码留空不改，GET 永不发送已保存请求体。
func TestAccountCustomGET(t *testing.T) {
	var accepted atomic.Bool
	server := newCustomBalanceServer(t, func(r *customReq) (int, string) {
		accepted.Store(r.method == "GET" && r.body == "")
		return 200, `{"data":{"balance":"0"}}`
	})
	a, p, _, _ := accountFixture(t, server.URL)
	d := ProviderAccountDraft{Config: QueryConfig{Mode: "custom", Method: "GET", URL: server.URL + "?token=query-secret-123", BalancePath: "data.balance", Body: `{"ignored":true}`}}
	result, err := saveAndRefreshProviderAccount(a, context.Background(), p.ID, d)
	if err != nil || !accepted.Load() || strings.Contains(result.Config.URL, "query-secret-123") || result.Balance.Amount == nil || *result.Balance.Amount != 0 {
		t.Fatalf("GET %+v %v", result, err)
	}
	d.Config = result.Config
	result, err = saveAndRefreshProviderAccount(a, context.Background(), p.ID, d)
	if err != nil || !accepted.Load() || result.Balance.Status.State != "success" {
		t.Fatalf("masked GET %+v %v", result, err)
	}
}

// TestAccountRefreshSkipsDeletedObjects 在真实在途 HTTP 中删除 Key 或供应商，批次仍继续刷新其他供应商且不恢复已删数据。
func TestAccountRefreshSkipsDeletedObjects(t *testing.T) {
	for _, removeProvider := range []bool{false, true} {
		name := "key"
		if removeProvider {
			name = "provider"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			started := make(chan struct{}, 1)
			release := make(chan struct{}, 1)
			var block atomic.Bool
			st := newSub2APIStub()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/auth/refresh":
					fmt.Fprint(w, `{"data":{"access_token":"acc","refresh_token":"fixture-rt-0"}}`)
				case "/api/v1/auth/me":
					fmt.Fprint(w, `{"data":{"balance":9}}`)
				case "/api/v1/subscriptions/summary":
					fmt.Fprint(w, `{"data":{}}`)
				case "/api/v1/keys":
					if block.Load() {
						select {
						case started <- struct{}{}:
						default:
						}
						<-release
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"total": 1, "items": []any{map[string]any{"key": "sk-wanted-full-secret", "name": "remote", "group_id": 1}}}})
				case "/api/v1/groups/available":
					fmt.Fprint(w, `{"data":[{"id":1,"name":"g"}]}`)
				case "/api/v1/groups/rates":
					fmt.Fprint(w, `{"data":{"1":2}}`)
				default:
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			defer close(release)
			_ = st
			a, p, k, _ := accountFixture(t, srv.URL)
			_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "fixture-rt-0"}})
			seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "manual"})
			draft := validDraft("survivor")
			draft.URL = srv.URL
			survivor, err := a.store.Create(ctx, draft)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = saveAndRefreshProviderAccount(a, ctx, survivor.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "custom", URL: srv.URL + "/api/v1/auth/me", Method: "GET", BalancePath: "data.balance"}}); err != nil {
				t.Fatal(err)
			}
			block.Store(true)
			done := make(chan struct{})
			var result ProviderAccountRefresh
			var refreshErr error
			go func() { defer close(done); result, refreshErr = a.RefreshProviderAccounts(ctx, "") }()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("query did not start")
			}
			if removeProvider {
				err = a.store.Delete(ctx, p.ID)
			} else {
				err = a.store.DeleteKey(ctx, k.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			release <- struct{}{}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("refresh did not finish after deletion")
			}
			if refreshErr != nil {
				t.Fatal(refreshErr)
			}
			found := false
			for _, account := range result.Accounts {
				if removeProvider && account.ProviderID == p.ID {
					t.Fatal("deleted provider returned")
				}
				if account.ProviderID == survivor.ID {
					found = account.Balance.Amount != nil && *account.Balance.Amount == 9
				}
			}
			if !found {
				t.Fatal("surviving provider result missing")
			}
			for _, query := range result.Keys {
				if query.KeyID == k.ID {
					t.Fatal("deleted key returned")
				}
			}
			var count int
			if err = a.store.db.QueryRow("SELECT COUNT(*) FROM provider_keys WHERE id=?", k.ID).Scan(&count); err != nil || count != 0 {
				t.Fatalf("deleted key restored: %d %v", count, err)
			}
			if _, err = a.RefreshProviderAccounts(ctx, ""); err != nil {
				t.Fatal("next refresh failed", err)
			}
		})
	}
}

// seedKeyQueryForTest 直接写入本地查询来源（不触发异步同步），供精确控制网络时序的测试使用。
func seedKeyQueryForTest(t *testing.T, a *Accounts, id string, d ProviderKeyQueryDraft) {
	t.Helper()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()
	ctx := context.Background()
	c := QueryConfig{}
	if !d.ReuseProvider {
		var err error
		c, err = normalizeQuery(d.Config, QueryConfig{}, "", true)
		if err != nil {
			t.Fatal(err)
		}
	}
	q := keyQueryDefaults(id)
	applyQueryDraft(&q, d)
	rowData := "{}"
	var docRaw string
	if err := a.store.db.QueryRowContext(ctx, "SELECT document FROM provider_keys WHERE id=?", id).Scan(&docRaw); err != nil {
		t.Fatal(err)
	}
	rowData = docRaw
	if err := a.writeKeyQuery(ctx, id, c, q, "seed-rev", []byte(rowData)); err != nil {
		t.Fatal(err)
	}
}

func kSecretForTest() string {
	return secretFixtureOne
}
