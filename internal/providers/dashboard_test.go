package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// TestProviderDashboard 核对批量读取与原概览一致、权限模式与顺序不丢失、查询凭据不出库，删除后不残留。
func TestProviderDashboard(t *testing.T) {
	ctx := context.Background()
	f := newModelFixture(t)
	a, err := NewAccounts(f.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.SaveModels(ctx, f.provider, ProviderModelsDraft{ModelIDs: f.ids}); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"alpha", "beta"} {
		if _, err = f.store.UpdateKey(ctx, f.keys[i], keyDraft(name, "private-call-"+name, 2-i)); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.store.SaveModelPermissions(ctx, f.keys[0], ProviderModelPermissions{ModelIDs: f.ids[:1]}); err != nil {
		t.Fatal(err)
	}
	if err = f.store.SaveModelPermissions(ctx, f.keys[1], ProviderModelPermissions{}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SaveProviderAccount(ctx, f.provider, ProviderAccountDraft{Config: QueryConfig{Mode: "sub2api", BaseURL: "https://local.example", RefreshToken: "fixture-rt", APIKey: "private-account"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = a.SaveProviderKeyQuery(ctx, f.keys[0], ProviderKeyQueryDraft{ReuseProvider: true, MultiplierSource: "manual", NameSource: "manual"}); err != nil {
		t.Fatal(err)
	}
	original, err := f.store.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data, err := a.Dashboard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(original, data.Snapshot) || len(data.Models[f.provider]) != 3 || data.Models[f.provider][0].Name != "alpha" {
		t.Fatal("概览或关联模型与详情不一致")
	}
	keys := data.Keys[f.provider]
	if len(keys) != 2 || keys[0].ID != f.keys[1] || keys[0].AllModels || len(data.Permissions[keys[0].ID]) != 0 || !reflect.DeepEqual(data.Permissions[keys[1].ID], f.ids[:1]) {
		t.Fatalf("凭据、权限或优先级错误: %+v", keys)
	}
	if data.Accounts[f.provider].Mode != "sub2api" || data.Accounts[f.provider].Amount != nil || data.Queries[f.keys[0]].MultiplierSource != "manual" {
		t.Fatal("余额或倍率来源不正确")
	}
	raw, err := json.Marshal(data)
	if err != nil || bytes.Contains(raw, []byte("private-")) {
		t.Fatal("序列化失败或包含凭据")
	}
	if _, err = f.store.db.Exec("UPDATE provider_key_queries SET document='{' WHERE key_id=?", f.keys[0]); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.db.Exec("UPDATE provider_accounts SET document='{' WHERE provider_id=?", f.provider); err != nil {
		t.Fatal(err)
	}
	data, err = a.Dashboard(ctx)
	if err != nil || data.AccountErrors[f.provider] == "" || data.Queries[f.keys[0]].MultiplierStatus.State != "failed" || len(data.Models[f.provider]) != 3 {
		t.Fatal("账户读取失败应独立标记并保留模型信息", err)
	}
	if err = f.store.Delete(ctx, f.provider); err != nil {
		t.Fatal(err)
	}
	data, err = a.Dashboard(ctx)
	if err != nil || len(data.Snapshot.Providers)+len(data.Models)+len(data.Accounts)+len(data.AccountErrors)+len(data.Queries)+len(data.Keys)+len(data.Permissions) != 0 {
		t.Fatal("供应商删除后仍残留关联数据", err)
	}
}
