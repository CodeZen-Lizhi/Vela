package records

import (
	"context"
	"testing"
	"time"
)

// TestListCountLifecycle 验证重复查询、筛选切换、活跃收尾、固定快照和清理都返回准确总数。
func TestListCountLifecycle(t *testing.T) {
	s, _ := fixture(t)
	ctx := context.Background()
	now := s.now()
	s.now = func() time.Time { return now }
	check := func(q Query, want int64) ListPage {
		t.Helper()
		p, err := s.List(ctx, q)
		if err != nil || p.Total != want || int64(len(p.Records)) != want {
			t.Fatalf("%+v 总数 %d，列表 %d，错误 %v", q, p.Total, len(p.Records), err)
		}
		return p
	}
	r := Record{ID: "a", StartedAt: now.UnixMilli(), State: "active"}
	save := func() {
		t.Helper()
		if err := s.save(ctx, r, false); err != nil {
			t.Fatal(err)
		}
	}
	save()
	active := Query{States: []string{"active"}}
	before := check(active, 1).Before
	last := s.listCount.Load()
	check(active, 1)
	if last == nil || s.listCount.Load() != last {
		t.Fatal("同一条件未复用计数")
	}
	check(Query{States: []string{"success"}}, 0)
	check(active, 1)
	r.State = "success"
	r.EndedAt = now.UnixMilli()
	save()
	check(active, 0)
	check(Query{}, 1)
	r.ID = "b"
	r.EndedAt++
	save()
	check(Query{}, 2)
	check(Query{Before: before}, 1)
	check(Query{}, 2)
	if n, err := s.Cleanup(ctx, now.UnixMilli()); err != nil || n != 1 {
		t.Fatalf("清理 %d %v", n, err)
	}
	check(Query{}, 1)
	now = now.Add(31 * 24 * time.Hour)
	check(Query{}, 0)
	if rows, err := s.Active(ctx, []string{"b"}); err != nil || len(rows) != 0 {
		t.Fatalf("过期记录仍可见 %v %v", rows, err)
	}
}
