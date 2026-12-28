package providers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/settings"
)

// TestIndependentRefreshCycles 通过真实 HTTP 与 SQLite 验证独立周期、手动字段保护、静默失败和主动失败反馈。
func TestIndependentRefreshCycles(t *testing.T) {
	var balances, keys atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		// 委托给共享桩逻辑不方便，直接内联固定响应并计数。
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			fmt.Fprint(w, `{"data":{"access_token":"{{TOKEN_tknrjcl6sm37dki2}}"}}`)
		case "/api/v1/auth/me":
			balances.Add(1)
			fmt.Fprint(w, `{"data":{"balance":8,"points":0}}`)
		case "/api/v1/subscriptions/summary":
			fmt.Fprint(w, `{"data":{}}`)
		case "/api/v1/keys":
			keys.Add(1)
			fmt.Fprint(w, `{"data":{"total":1,"items":[{"key":"fixture-key","name":"remote-name","group_id":1}]}}`)
		case "/api/v1/groups/rates":
			fmt.Fprint(w, `{"data":{"1":0.75}}`)
		case "/api/v1/groups/available":
			fmt.Fprint(w, `{"data":[{"id":1,"name":"g"}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a, p := combinedFixture(t, server.URL)
	ctx := context.Background()
	var notifications atomic.Int32
	a.OnBackgroundRefresh = func() { notifications.Add(1) }
	if _, err := saveAndRefreshProviderAccount(a, ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-rt-0"}}); err != nil {
		t.Fatal(err)
	}
	k, err := a.store.CreateKey(ctx, p.ID, keyDraft("manual-name", "fixture-key", 1))
	if err != nil {
		t.Fatal(err)
	}
	seedKeyQueryForTest(t, a, k.ID, ProviderKeyQueryDraft{ReuseProvider: true, NameSource: "manual", MultiplierSource: "upstream"})
	// 先同步一次确认自动倍率 0.75 可用，再重置计数器验证定时周期。
	a.SyncProviderAccounts(ctx, p.ID, false, true)
	keys.Load()
	time.Sleep(20 * time.Millisecond)
	waitForKeyQuery(t, a, k.ID, func(q ProviderKeyQuery) bool { return q.MultiplierStatus.State == "success" })
	time.Sleep(50 * time.Millisecond)
	balances.Store(0)
	keys.Store(0)
	notifications.Store(0)
	ticks := make(chan time.Time)
	read := make(chan struct{}, 1)
	done := make(chan error, 1)
	config := settings.AccountRefresh{Enabled: true, Minutes: 1, KeyEnabled: true, KeyMinutes: 3}
	go func() {
		done <- a.run(ctx, func(context.Context) (settings.AccountRefresh, error) { read <- struct{}{}; return config, nil }, ticks)
	}()
	now := time.Now()
	tick := func(seconds int) {
		t.Helper()
		select {
		case ticks <- now.Add(time.Duration(seconds) * time.Second):
		case <-time.After(3 * time.Second):
			t.Fatal("调度未响应")
		}
		<-read
	}
	tick(0)
	tick(60)
	tick(61)
	if balances.Load() != 1 || keys.Load() != 0 || notifications.Load() != 1 {
		t.Fatalf("余额周期的余额/Key/完成通知次数错误: %d/%d/%d", balances.Load(), keys.Load(), notifications.Load())
	}
	tick(180)
	tick(181)
	if balances.Load() != 2 || keys.Load() != 1 || notifications.Load() != 2 {
		t.Fatalf("独立周期的余额/Key/完成通知次数错误: %d/%d/%d", balances.Load(), keys.Load(), notifications.Load())
	}
	close(ticks)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	beforeBalance, err := a.ProviderAccount(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	beforeKey, err := a.ProviderKeyQuery(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	if err = a.RefreshBackground(ctx, true, true); err != nil {
		t.Fatal(err)
	}
	afterBalance, _ := a.ProviderAccount(ctx, p.ID)
	afterKey, _ := a.ProviderKeyQuery(ctx, k.ID)
	if !reflect.DeepEqual(beforeBalance.Balance, afterBalance.Balance) || !reflect.DeepEqual(beforeKey, afterKey) {
		t.Fatal("后台失败改变有效值或失败状态")
	}
	list, err := a.store.Keys(ctx, p.ID)
	if err != nil || list[0].Name != "manual-name" || *list[0].Multiplier != 0.75 {
		t.Fatal("后台失败覆盖Key", err)
	}
	if _, err = a.RefreshProviderAccounts(ctx, ""); err != nil {
		t.Fatal(err)
	}
	manual, _ := a.ProviderAccount(ctx, p.ID)
	manualKey, _ := a.ProviderKeyQuery(ctx, k.ID)
	if manual.Balance.Status.State != "failed" || manualKey.MultiplierStatus.State != "failed" {
		t.Fatal("主动刷新未反馈失败")
	}
}
