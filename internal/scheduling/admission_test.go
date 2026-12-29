package scheduling

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// TestAdmissionWait 验证并发等待不持锁、不占名额，能及时取消且不会越过上限。
func TestAdmissionWait(t *testing.T) {
	for _, mode := range []string{"release", "cancel", "timeout", "full", "fallback"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := NewRuntime()
				c := runtimeCandidate("a", 0, 0, nil)
				c.Key.ConcurrencyLimit = 1
				lease, err := r.Acquire(c)
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Finish(Outcome{})
				candidates := []Candidate{c}
				if mode == "fallback" {
					candidates = append(candidates, runtimeCandidate("b", 1, 0, nil))
				}
				if mode == "full" {
					r.waiting = maxWaiters
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan struct{})
				go func() {
					defer close(done)
					ranked, failure, waited, err := r.rankForAdmission(ctx, SchedulingPolicy{Strategy: FixedOrder}, Request{}, candidates)
					switch mode {
					case "release", "fallback":
						if err != nil || len(ranked) != 1 || mode == "fallback" && (ranked[0].Key.ID != "b" || waited != 0) || mode == "release" && waited != time.Millisecond {
							t.Errorf("选路异常 %v %v %v", ranked, err, waited)
						}
					case "cancel":
						if !errors.Is(err, context.Canceled) {
							t.Errorf("取消未生效 %v", err)
						}
					default:
						if err != nil || failure.Status != 429 || failure.Outcome.RetryAfter != time.Second || mode == "timeout" && waited != admissionWindow || mode == "full" && waited != 0 {
							t.Errorf("等待异常 %v %v %v", failure, err, waited)
						}
					}
				}()
				synctest.Wait()
				if mode == "release" {
					time.Sleep(time.Millisecond)
					lease.Finish(Outcome{})
				}
				if mode == "cancel" {
					cancel()
				}
				<-done
				if mode != "full" && r.waiting != 0 {
					t.Fatal("未释放等待名额")
				}
			})
		})
	}
}

// TestAdmissionRPM 验证跨 Key 选择最近恢复窗口，窗口即将到期时按原请求重新排序。
func TestAdmissionRPM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRuntime()
		a, b := runtimeCandidate("a", 0, 0, nil), runtimeCandidate("b", 1, 0, nil)
		a.Key.RPMLimit, b.Key.RPMLimit = 1, 1
		finishRuntime(t, r, a, Outcome{})
		time.Sleep(10 * time.Second)
		finishRuntime(t, r, b, Outcome{})
		rank := func() ([]Candidate, AttemptResult, time.Duration, error) {
			return r.rankForAdmission(t.Context(), SchedulingPolicy{Strategy: FixedOrder}, Request{}, []Candidate{b, a})
		}
		_, failure, waited, err := rank()
		if err != nil || failure.Status != 429 || failure.Outcome.RetryAfter != 50*time.Second || waited != 0 {
			t.Fatalf("RPM %v %v %v", failure, waited, err)
		}
		time.Sleep(50*time.Second - time.Millisecond)
		ranked, _, waited, err := rank()
		if err != nil || len(ranked) != 1 || ranked[0].Key.ID != "a" || waited != time.Millisecond {
			t.Fatalf("RPM 到期 %v %v %v", ranked, waited, err)
		}
	})
}

// TestAdmissionProtection 验证限流冷却与熔断叠加 RPM 时仍属不可用，恢复建议取最早可用的 Key。
func TestAdmissionProtection(t *testing.T) {
	r, _ := runtimeClock()
	a, b := runtimeCandidate("a", 0, 0, nil), runtimeCandidate("b", 1, 0, nil)
	a.Key.RPMLimit = 1
	finishRuntime(t, r, a, Outcome{RateLimited: true, RetryAfter: 10 * time.Second})
	finishRuntime(t, r, b, Outcome{Penalty: Unavailable, RetryAfter: 90 * time.Second})
	blocked := r.admissionFailure([]Candidate{b, a})
	if blocked.Status != 503 || blocked.Outcome.RetryAfter != time.Minute || !errors.Is(r.UnavailableReason(a), ErrCooldown) {
		t.Fatalf("冷却与 RPM 叠加错误: %+v", blocked)
	}
	ranked, blocked, waited, err := r.rankForAdmission(t.Context(), SchedulingPolicy{Strategy: FixedOrder}, Request{}, []Candidate{a, b})
	if err != nil || len(ranked) != 0 || blocked.Status != 503 || blocked.Outcome.RetryAfter != time.Minute || waited != 0 {
		t.Fatalf("阻断状态错误: %+v %v %v", blocked, waited, err)
	}
	c := runtimeCandidate("c", 2, 0, nil)
	ranked, _, waited, err = r.rankForAdmission(t.Context(), SchedulingPolicy{Strategy: FixedOrder}, Request{}, []Candidate{a, b, c})
	if err != nil || len(ranked) != 1 || ranked[0].Key.ID != "c" || waited != 0 {
		t.Fatalf("未选可用目标: %+v %v %v", ranked, waited, err)
	}
}
