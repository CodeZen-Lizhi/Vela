package records

import (
	"context"
	"math"
	"testing"

	"github.com/CodeZen-Lizhi/vela/internal/models"
)

// TestRepairTransferSettlementsRestoresKnownUsage 验证旧版被 503 连坐清空的用量、费用和错误首字在升级后恢复且不重复累加。
func TestRepairTransferSettlementsRestoresKnownUsage(t *testing.T) {
	s, catalog := fixture(t)
	one := 1.0
	started := s.now().UnixMilli()
	usage := parseUsage([]byte(`{"usage":{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":200}}}`), "openai:responses")
	cost, _ := estimate(models.Pricing{Base: []models.Rate{{Key: "input", Price: 2, Unit: "million_tokens"}, {Key: "output", Price: 8, Unit: "million_tokens"}, {Key: "cache_read", Price: 0.5, Unit: "million_tokens"}}}, usage, &one, "", s.now())
	fb1, fb2 := int64(6800), int64(25300)
	r := Record{
		ID: "legacy-transfer", StartedAt: started, EndedAt: started + 32000, DurationMillis: 32000,
		ModelID: "m1", Model: "logical", ModelName: "测试模型", ProviderID: "p2", Protocol: "openai:responses", Stream: true,
		State: "success", Execution: "transfer", FirstByteMillis: &fb1, UnknownCosts: 1,
		Attempts: []Attempt{
			{Target: Target{ProviderID: "p1", KeyID: "k1", KeyName: "k1", Multiplier: &one}, Number: 1, Status: 503, StartedAt: started, DurationMillis: 6860, FirstByteMillis: &fb1, Error: "上游返回状态 503"},
			{Target: Target{ProviderID: "p2", KeyID: "k2", KeyName: "k2", Multiplier: &one}, Number: 2, Status: 200, StartedAt: started + 6900, DurationMillis: 25800, FirstByteMillis: &fb2, Usage: usage, Cost: cost},
		},
	}
	// 直接按旧库快照落库，模拟尚未升级的历史数据。
	if err := s.save(context.Background(), r, true); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM settings WHERE name=?`} {
		if _, err := catalog.DB().Exec(q, settlementRepairMarker); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := catalog.DB().Exec(`DELETE FROM settings WHERE name='records-overview-v2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.DB().Exec(`DELETE FROM request_overview`); err != nil {
		t.Fatal(err)
	}
	repaired, err := New(catalog.DB())
	if err != nil {
		t.Fatal(err)
	}
	got, err := repaired.Get(context.Background(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantFirstByte := int64(6900) + fb2
	if got.Usage == nil || got.Usage.Context != 1000 || got.Usage.Output != 50 || got.Usage.CacheRead != 200 {
		t.Fatalf("历史成功用量未恢复: %+v", got.Usage)
	}
	if got.Cost == nil || cost == nil || math.Abs(*got.Cost-*cost) > 1e-12 || got.UnknownCosts != 0 {
		t.Fatalf("历史费用未恢复: cost=%v want=%v unknown=%d", got.Cost, cost, got.UnknownCosts)
	}
	if got.FirstByteMillis == nil || *got.FirstByteMillis != wantFirstByte {
		t.Fatalf("历史首字未对齐交付尝试: got=%v want=%d", got.FirstByteMillis, wantFirstByte)
	}
	_, logical, _ := overviewSums(t, repaired)
	if logical.UnknownUsage != 0 || logical.UnknownCost != 0 || logical.Tokens != 1050 {
		t.Fatalf("概览累计未随修复重建: %+v", logical)
	}
	if _, err = New(catalog.DB()); err != nil {
		t.Fatal(err)
	}
	var tokens, unknownUsage, unknownCost int64
	var totalCost float64
	if err := catalog.DB().QueryRow(`SELECT SUM(tokens),SUM(unknown_usage),SUM(unknown_cost),SUM(cost) FROM request_totals`).Scan(&tokens, &unknownUsage, &unknownCost, &totalCost); err != nil ||
		tokens != 1050 || unknownUsage != 0 || unknownCost != 0 || math.Abs(totalCost-*cost) > 1e-12 {
		t.Fatalf("重复打开重复累计: tokens=%d cost=%v uu=%d uc=%d err=%v", tokens, totalCost, unknownUsage, unknownCost, err)
	}
}
