package records

import (
	"math"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/models"
)

// TestFastPricingAlias 验证 Fast 两种名称共用计价，保留同名优先、模式倍率、阶梯及未知档位边界。
func TestFastPricingAlias(t *testing.T) {
	factor, key := 2.0, 0.045
	fast := models.Mode{Name: "fast", Rates: []models.Rate{{Key: "input", Price: 4}}, Tiers: []models.Tier{{Above: 1000, Rates: []models.Rate{{Key: "input", Price: 8}}}}}
	priority := models.Mode{Name: "priority", Multiplier: &factor}
	for _, tc := range []struct {
		// name 标识场景；tier 是实际请求值，modes 是历史模式配置，want 为估算 USD，负值表示未知。
		name, tier string
		modes      []models.Mode
		want       float64
	}{
		{"priority使用fast阶梯", "priority", []models.Mode{fast}, 0.00072},
		{"fast使用priority倍率", "fast", []models.Mode{priority}, 0.00036},
		{"priority同名优先", "priority", []models.Mode{fast, priority}, 0.00036},
		{"fast同名优先", "fast", []models.Mode{priority, fast}, 0.00072},
		{"未知不套价", "other", []models.Mode{fast, priority}, -1},
		{"缺少fast价格", "priority", nil, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := models.Pricing{Base: []models.Rate{{Key: "input", Price: 2}}, Modes: tc.modes}
			cost, _ := estimate(p, &Usage{Input: 2000, Context: 2000}, &key, tc.tier, time.Now())
			if tc.want < 0 {
				if cost != nil {
					t.Fatalf("未知档位被计价: %v", *cost)
				}
			} else if cost == nil || math.Abs(*cost-tc.want) > 1e-12 {
				t.Fatalf("费用=%v, want %.12f", cost, tc.want)
			}
		})
	}
}
