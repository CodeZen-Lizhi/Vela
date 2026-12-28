package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestAccountSaveLifecycle 验证「保存」零上游请求、「测试余额」只返回临时结果、「保存并同步」先落库再异步同步受影响范围。
func TestAccountSaveLifecycle(t *testing.T) {
	st := newSub2APIStub()
	server := st.server(t)
	a, p, k, other := accountFixture(t, server.URL)
	ctx := context.Background()
	d := ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-rt-0"}}
	saved, err := a.SaveProviderAccount(ctx, p.ID, d)
	if err != nil || st.refreshes.Load() != 0 || st.meCalls.Load() != 0 || saved.Balance.Amount != nil {
		t.Fatalf("保存不应联网或产生余额：refreshes=%d err=%v", st.refreshes.Load(), err)
	}
	v, err := a.ValidateProviderAccount(ctx, p.ID, d)
	if err != nil || v.ID == "" || v.Balance.Status.State != "success" || v.Balance.Amount == nil || *v.Balance.Amount != 15 || st.refreshes.Load() != 1 {
		t.Fatalf("测试余额结果错误：%+v %v", v, err)
	}
	stored, err := a.ProviderAccount(ctx, p.ID)
	if err != nil || stored.Balance.Amount != nil {
		t.Fatal("测试余额写入了正式余额", err)
	}
	c, _, _, err := a.accountConfig(ctx, "provider_accounts", p.ID)
	if err != nil || c.RefreshToken != "fixture-rt-0" {
		t.Fatal("测试余额保存了草稿配置", err)
	}
	// 无连接变化点「保存并同步」只查余额，不查 Key。
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "manual"})
	st.items = []map[string]any{{"key": "sk-wanted-full-secret", "name": "remote-name", "group_id": 1}}
	beforeKeys := st.keyCalls.Load()
	if _, err = a.SaveProviderAccountAndSync(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	waitForBalance(t, a, p.ID, func(b AccountBalance) bool { return b.Amount != nil && *b.Amount == 15 })
	time.Sleep(100 * time.Millisecond)
	if st.keyCalls.Load() != beforeKeys {
		t.Fatalf("无连接变化保存并同步不应查 Key：keyCalls=%d", st.keyCalls.Load())
	}
	// 单改币种/余额路径不查 Key。
	d.Config.Currency = "USD"
	_, _ = a.SaveProviderAccountAndSync(ctx, p.ID, d)
	time.Sleep(100 * time.Millisecond)
	if st.keyCalls.Load() != beforeKeys {
		t.Fatal("仅改币种不应查 Key")
	}
	// 修改站点/认证（这里改 Refresh Token）触发跟随 Key 的自动字段同步，手动 Key 不变。
	d.Config.RefreshToken = "fixture-new-token"
	st.mu.Lock()
	st.currentRT = "fixture-new-token"
	st.mu.Unlock()
	if _, err = a.SaveProviderAccountAndSync(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	waitForKeyQuery(t, a, k.ID, func(q ProviderKeyQuery) bool {
		return q.NameStatus.State == "success" && q.NameStatus.LastSuccess.After(time.Now().Add(-time.Minute))
	})
	keys, _ := a.store.Keys(ctx, p.ID)
	if keys[0].Name != "remote-name" || keys[1].Name != other.Name {
		t.Fatalf("同步范围错误：%+v", keys)
	}
	// 切换为自定义 API：跟随自动项切回手动并保留当前名称/倍率；独立 Sub2API 覆盖不受影响。
	if _, err = a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	qNow := a.RefreshProviderKeySyncForTest(t, k.ID)
	_ = qNow
	// 重新设为自动倍率后切自定义
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	seedKeyQueryForTest(t, a, other.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-new-token"}, NameSource: "upstream_key"})
	c2 := QueryConfig{Mode: "custom", Method: "GET", URL: server.URL, BalancePath: "data"}
	customSrv := newCustomBalanceServer(t, func(r *customReq) (int, string) { return 200, `{"amount":3}` })
	c2.URL = customSrv.URL
	c2.BalancePath = "amount"
	if _, err = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: c2}); err != nil {
		t.Fatal(err)
	}
	qk, _ := a.ProviderKeyQuery(ctx, k.ID)
	qo, _ := a.ProviderKeyQuery(ctx, other.ID)
	if qk.NameSource != "manual" || qk.MultiplierSource != "manual" || !qo.ReuseProvider == false && qo.NameSource != "upstream_key" {
		t.Fatalf("切自定义后来源不正确: %+v %+v", qk, qo)
	}
	if !qo.ReuseProvider && qo.NameSource != "upstream_key" {
		t.Fatalf("独立覆盖被波及: %+v", qo)
	}
	// 再切回 Sub2API 不自动恢复上游来源。
	d.Config.RefreshToken = "fixture-new-token"
	if _, err = a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	qk, _ = a.ProviderKeyQuery(ctx, k.ID)
	if qk.NameSource != "manual" || qk.MultiplierSource != "manual" {
		t.Fatalf("切回 Sub2API 自动恢复了手动项: %+v", qk)
	}
}

func waitForBalance(t *testing.T, a *Accounts, id string, ok func(AccountBalance) bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		acc, err := a.ProviderAccount(context.Background(), id)
		if err == nil && ok(acc.Balance) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("等待余额落库超时")
}

// TestAccountSaveAndSyncIndependentUnaffected 验证改默认连接不波及独立覆盖 Key，独立覆盖也不因默认改自定义而失效。
func TestAccountSaveAndSyncIndependentUnaffected(t *testing.T) {
	st1 := newSub2APIStub()
	st1.setItems([]map[string]any{{"key": "sk-wanted-full-secret", "name": "default-name", "group_id": 1}}, []map[string]any{{"id": 1, "name": "g1"}}, map[string]any{"1": 2})
	srv1 := st1.server(t)
	st2 := newSub2APIStub()
	st2.setItems([]map[string]any{{"key": "sk-other-full-secret", "name": "indep-name", "group_id": 2}}, []map[string]any{{"id": 2, "name": "g2"}}, map[string]any{"2": 3})
	srv2 := st2.server(t)
	a, p, k, other := accountFixture(t, srv1.URL)
	ctx := context.Background()
	_, _ = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv1.URL, RefreshToken: "rt-default-old"}})
	st1.mu.Lock()
	st1.currentRT = ""
	st1.mu.Unlock()
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	seedKeyQueryForTest(t, a, other.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", BaseURL: srv2.URL, RefreshToken: "fixture-rt-0"}, NameSource: "upstream_key", MultiplierSource: "upstream"})
	// 改默认连接 Refresh Token：只同步 k，不同步 other。
	_, err := a.SaveProviderAccountAndSync(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: srv1.URL, RefreshToken: "rt-default-new"}})
	if err != nil {
		t.Fatal(err)
	}
	waitForKeyQuery(t, a, k.ID, func(q ProviderKeyQuery) bool { return q.NameStatus.State == "success" })
	time.Sleep(50 * time.Millisecond)
	if st2.keyCalls.Load() != 0 {
		t.Fatalf("默认连接保存同步波及独立覆盖连接：%d", st2.keyCalls.Load())
	}
	keys, _ := a.store.Keys(ctx, p.ID)
	if keys[0].Name != "default-name" || keys[1].Name != "manual" {
		t.Fatalf("key sync scope wrong: %+v", keys)
	}
	// 保存 Key 时修改独立覆盖连接只同步该 Key（异步）。
	before1 := st1.keyCalls.Load()
	_, err = a.SaveProviderKeyQuery(ctx, other.ID, ProviderKeyQueryDraft{ReuseProvider: false, Config: QueryConfig{Mode: "sub2api", BaseURL: srv2.URL, RefreshToken: "fixture-rt-0"}, NameSource: "upstream_group", MultiplierSource: "upstream"})
	if err != nil {
		t.Fatal(err)
	}
	waitForKeyQuery(t, a, other.ID, func(q ProviderKeyQuery) bool {
		return q.NameSource == "upstream_group" && q.NameStatus.State == "success"
	})
	keys, _ = a.store.Keys(ctx, p.ID)
	if keys[1].Name != "g2" || st1.keyCalls.Load() != before1 {
		t.Fatalf("独立覆盖保存同步范围错误: %+v", keys)
	}
}

// TestAccountValidationFailureAndRotation 验证测试余额的轮换凭据跨取消与后续保存保持有效，不查询订阅、不写正式余额。
func TestAccountValidationFailureAndRotation(t *testing.T) {
	var refreshes, extras atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			fmt.Fprintf(w, `{"data":{"access_token":"fixture-access","refresh_token":"rotated-%d"}}`, refreshes.Add(1))
		case "/api/v1/auth/me":
			if fail.Load() {
				http.Error(w, "fixture-unavailable", 503)
			} else {
				fmt.Fprint(w, `{"data":{"balance":7}}`)
			}
		default:
			extras.Add(1)
			http.Error(w, "unexpected query", 404)
		}
	}))
	defer server.Close()
	a, p, _, _ := accountFixture(t, server.URL)
	ctx := context.Background()
	d := ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "input-token"}}
	if _, err := a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	d.Config.RefreshToken = ""
	v, err := a.ValidateProviderAccount(ctx, p.ID, d)
	if err != nil || v.Balance.Status.State != "success" {
		t.Fatal("验证失败", err)
	}
	a.DiscardProviderAccountValidation(p.ID, v.ID)
	requireRotationToken(t, a, "provider_accounts", p.ID, "rotated-1")
	account, err := a.ProviderAccount(ctx, p.ID)
	if err != nil || account.Balance.Amount != nil {
		t.Fatal("取消验证应用了余额", err)
	}
	// 留空/掩码保留原令牌的草稿保存不能覆盖已落库的轮换令牌。
	d.Config.RefreshToken = ""
	if _, err = a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, "rotated-1")
	// 验证新草稿令牌并立即保存（未 Discard）：保存采用已生效的轮换令牌。
	d.Config.RefreshToken = "second-draft-token"
	stSrv := server
	_ = stSrv
	wantNext := fmt.Sprintf("rotated-%d", refreshes.Load()+1)
	v, err = a.ValidateProviderAccount(ctx, p.ID, d)
	if err != nil || v.Balance.Status.State != "success" {
		t.Fatalf("second validate failed: %+v %v", v, err)
	}
	_, err = a.SaveProviderAccount(ctx, p.ID, d)
	if err != nil {
		t.Fatal(err)
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, wantNext)
	if account.Balance.Amount != nil {
		// 账户仍无正式余额（保存不带测试余额）
		t.Fatal("保存应用了测试余额")
	}
	// 失败验证仍保存配置且保留原状态，不写测试失败状态到正式余额。
	fail.Store(true)
	d.Config.RefreshToken = "third-draft-token"
	wantNext = fmt.Sprintf("rotated-%d", refreshes.Load()+1)
	v, err = a.ValidateProviderAccount(ctx, p.ID, d)
	if err != nil || v.Balance.Status.State != "failed" {
		t.Fatalf("失败验证没有返回结果: %+v %v", v, err)
	}
	if _, err = a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	account, _ = a.ProviderAccount(ctx, p.ID)
	if account.Balance.Amount != nil || account.Balance.Status.State == "failed" {
		t.Fatalf("测试失败污染正式余额: %+v", account.Balance)
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, wantNext)
	if extras.Load() != 0 {
		t.Fatalf("测试余额查询了订阅等额外接口：%d", extras.Load())
	}
}

// TestAccountValidationSingleUseRotation 旧 Token 立即失效时，保存采用测试时已轮换的令牌，不重用已失效旧令牌。
func TestAccountValidationSingleUseRotation(t *testing.T) {
	var used []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" {
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad request", 400)
				return
			}
			rt := body["refresh_token"]
			used = append(used, rt)
			want := fmt.Sprintf("token-%d", len(used)-1)
			if rt != want {
				http.Error(w, "refresh token already consumed", 401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"access" + "_token": fmt.Sprintf("access-%d", len(used)), "refresh_token": fmt.Sprintf("token-%d", len(used))}})
			return
		}
		fmt.Fprint(w, `{"data":{"balance":9}}`)
	}))
	defer server.Close()
	a, p, _, _ := accountFixture(t, server.URL)
	ctx := context.Background()
	d := ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "token-0"}}
	if _, err := a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	// 保存与同步一次触发轮换到 token-1。
	a.SyncProviderAccounts(ctx, p.ID, true, false)
	requireRotationToken(t, a, "provider_accounts", p.ID, "token-1")
	// 草稿使用掩码/留空，保存不联网也不回退旧 token。
	if _, err := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: "***"}}); err != nil {
		t.Fatal(err)
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, "token-1")
	if len(used) != 1 {
		t.Fatalf("本地保存触发了网络认证: %v", used)
	}
}
