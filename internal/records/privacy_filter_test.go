package records

import (
	"context"
	"strconv"
	"testing"

	"github.com/CodeZen-Lizhi/vela/internal/privacy"
)

// TestFilteredPrivacyStats 验证跨页筛选、同一请求多类凭据去重和拦截统计。
func TestFilteredPrivacyStats(t *testing.T) {
	store, _ := fixture(t)
	ctx := context.Background()
	for i := 1; i <= 44; i++ {
		summary := &privacy.PrivacySummary{Kinds: map[string]int{"WORKDIR": 1}, Hits: 1}
		if i%2 == 0 {
			summary.Kinds = map[string]int{"PASSWORD": 2, "PRIVATE_KEY": 1, "EMAIL": 1}
			summary.Hits = 4
			summary.Blocked = i == 44
		}
		r := Record{ID: strconv.Itoa(i), StartedAt: int64(i), EndedAt: int64(i + 1), Privacy: summary}
		if err := store.save(ctx, r, true); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.FilteredPrivacyStats(ctx, 0, 100, 2, "secrets", "masked")
	if err != nil || page.Total != 21 || page.CredentialRequests != 21 || len(page.Rows) != 1 || page.Rows[0].ID != "2" || page.Hits != 84 {
		t.Fatalf("第二页统计异常 %+v %v", page, err)
	}
	page, err = store.FilteredPrivacyStats(ctx, 0, 100, 1, "personal", "blocked")
	if err != nil || page.Total != 1 || page.Blocked != 1 || page.CredentialRequests != 1 || page.Kinds["PASSWORD"] != 2 {
		t.Fatalf("个人信息拦截统计异常 %+v %v", page, err)
	}
	page, err = store.FilteredPrivacyStats(ctx, 0, 100, 1, "environment", "")
	if err != nil || page.Total != 22 || page.CredentialRequests != 0 || len(page.Rows) != 20 {
		t.Fatalf("环境信息统计异常 %+v %v", page, err)
	}
	page, err = store.PrivacyStats(ctx, 0, 100, 1)
	if err != nil || page.Total != 44 || page.CredentialRequests != 22 || page.Blocked != 1 {
		t.Fatalf("未筛选统计异常 %+v %v", page, err)
	}
}
