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

// TestRotationSiteBoundary 同一旧令牌对应不同站点时，默认连接轮换不得改写另一站点的独立连接。
func TestRotationSiteBoundary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"access" + "_token": "simulated", "refresh" + "_token": "next-token"}})
			return
		}
		fmt.Fprint(w, `{"data":{"balance":8}}`)
	}))
	defer server.Close()
	a, p, k, _ := accountFixture(t, server.URL)
	localValue := "shared-fixture"
	c := QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: localValue}
	seedRotationConfig(t, a, "provider_accounts", p.ID, c, ProviderAccount{ProviderID: p.ID}, "account")
	c.BaseURL = "https://another.invalid"
	seedRotationConfig(t, a, "provider_key_queries", k.ID, c, ProviderKeyQuery{KeyID: k.ID, NameSource: "manual", MultiplierSource: "manual"}, "independent")
	a.SyncProviderAccounts(context.Background(), p.ID, true, false)
	requireRotationToken(t, a, "provider_accounts", p.ID, "next-token")
	requireRotationToken(t, a, "provider_key_queries", k.ID, "shared-fixture")
}

// TestValidationWaitsForRotation 测试余额与正式刷新共享认证等待，取消等待不能消耗旧令牌，重试必须使用新令牌。
func TestValidationWaitsForRotation(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" {
			n := calls.Add(1)
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["refresh_token"] != fmt.Sprintf("fixture-%d", n-1) {
				t.Error("续期未使用最新令牌")
				w.WriteHeader(400)
				return
			}
			if n == 1 {
				close(started)
				<-release
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"access" + "_token": "simulated", "refresh" + "_token": fmt.Sprintf("fixture-%d", n)}})
			return
		}
		fmt.Fprint(w, `{"data":{"balance":8}}`)
	}))
	defer server.Close()
	defer close(release)
	a, p, _, _ := accountFixture(t, server.URL)
	ctx := context.Background()
	localValue := "fixture-0"
	d := ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: localValue}}
	if _, err := a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	d.Config.RefreshToken = ""
	done := make(chan struct{})
	go func() { defer close(done); a.SyncProviderAccounts(ctx, p.ID, true, false) }()
	awaitRotationRequest(t, started)
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	v, err := a.ValidateProviderAccount(short, p.ID, d)
	if err != nil || v.Balance.Status.State != "failed" || calls.Load() != 1 {
		t.Fatalf("等待期间重复交换或未取消: %v %d", err, calls.Load())
	}
	testDone := make(chan bool, 1)
	go func() {
		result, e := a.ValidateProviderAccount(ctx, p.ID, d)
		testDone <- e == nil && result.Balance.Status.State == "success"
	}()
	release <- struct{}{}
	awaitRotationRequest(t, done)
	if !<-testDone || calls.Load() != 2 {
		t.Fatal("续期后测试余额失败")
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, "fixture-2")
}

// TestAccountModeChangeRollback 拒绝来源更新时账户与所有自动项都应保持原值。
func TestAccountModeChangeRollback(t *testing.T) {
	a, p, k, _ := accountFixture(t, "https://fixture.invalid")
	ctx := context.Background()
	localValue := "origin"
	d := ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", RefreshToken: localValue}}
	if _, err := a.SaveProviderAccount(ctx, p.ID, d); err != nil {
		t.Fatal(err)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "upstream_key", MultiplierSource: "upstream"})
	if _, err := a.store.db.Exec(`CREATE TRIGGER reject_manual BEFORE UPDATE ON provider_key_queries BEGIN SELECT RAISE(ABORT,'reject'); END`); err != nil {
		t.Fatal(err)
	}
	custom := ProviderAccountDraft{Config: QueryConfig{Mode: "custom", URL: "https://fixture.invalid/balance", BalancePath: "balance"}}
	if _, err := a.SaveProviderAccountAndSync(ctx, p.ID, custom); err == nil {
		t.Fatal("来源写入失败仍报告成功")
	}
	requireRotationToken(t, a, "provider_accounts", p.ID, "origin")
	q, err := a.ProviderKeyQuery(ctx, k.ID)
	if err != nil || q.NameSource != "upstream_key" || q.MultiplierSource != "upstream" {
		t.Fatal("事务失败未保留自动来源", err)
	}
}
