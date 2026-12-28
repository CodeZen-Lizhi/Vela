package providers

import (
	"context"
	"testing"
)

// TestAccountModeCurrency 验证自定义原币种切到 Sub2API 后使用预设币种与现金/积分细项，且旧方式被拒绝。
func TestAccountModeCurrency(t *testing.T) {
	st := newSub2APIStub()
	server := st.server(t)
	a, p, _, _ := accountFixture(t, server.URL)
	ctx := context.Background()
	customSrv := newCustomBalanceServer(t, func(r *customReq) (int, string) {
		return 200, `{"data":{"balance":42}}`
	})
	_, err := saveAndRefreshProviderAccount(a, ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "custom", URL: customSrv.URL, Method: "GET", BalancePath: "data.balance", Currency: "CNY"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := saveAndRefreshProviderAccount(a, ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: server.URL, RefreshToken: "fixture-rt-0", Currency: "CNY"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Balance.Currency != "USD" || result.Balance.Cash == nil || *result.Balance.Amount != 15 || result.Balance.Points == nil {
		t.Fatalf("内置方式错误继承旧币种或缺少细项：%+v", result.Balance)
	}
	for _, mode := range []string{"newapi", "usage_api"} {
		if _, err = a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: mode, APIKey: "x"}}); err == nil {
			t.Fatalf("已移除的接入方式仍被接受: %s", mode)
		}
	}
}
