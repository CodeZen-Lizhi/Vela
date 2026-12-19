package scheduling

import (
	"context"
	"net/http"
	"time"
)

const (
	// admissionWindow 限制初次准入等待，计入已有的两秒等待预算。
	admissionWindow = 250 * time.Millisecond
	// maxWaiters 限制单个运行时保留的待调度请求数。
	maxWaiters = 64
)

// capacityLocked 在没有可用目标时计算最早可重试时间。并发释放不可预测，只给出重试建议。
// 同一 Key 同时受多个限制时取最晚的已知期限，不同 Key 之间取最早。调用方持锁。
func (r *Runtime) capacityLocked(candidates []Candidate) (failure AttemptResult, concurrent bool) {
	now := r.now()
	for _, c := range candidates {
		s := r.keys[c.Key.ID]
		if s == nil || !candidateEnabled(c) || s.version != c.CredentialVersion {
			continue
		}
		reason := s.unavailable(c, now)
		if reason == nil {
			continue
		}
		delay := s.health.CooldownUntil.Sub(now)
		if s.health.CircuitOpen {
			delay = max(delay, s.health.NextProbe.Sub(now))
		}
		if n := c.Key.RPMLimit; n > 0 && len(s.usage.admitted) >= n {
			delay = max(delay, s.usage.admitted[len(s.usage.admitted)-n].Add(time.Minute).Sub(now))
		}
		status := http.StatusServiceUnavailable
		if reason == ErrRPM || reason == ErrConcurrency {
			status = http.StatusTooManyRequests
			if reason == ErrConcurrency && delay <= 0 {
				concurrent = true
				delay = time.Second
			}
		}
		if failure.Status == 0 || delay > 0 && (failure.Outcome.RetryAfter <= 0 || delay < failure.Outcome.RetryAfter) {
			failure.Status = status
			failure.Outcome.RetryAfter = max(0, delay)
		}
	}
	return failure, concurrent
}

// rankForAdmission 在所有候选繁忙时等待释放或窗口到期。检查与订阅共用锁，避免遗漏释放通知。
func (r *Runtime) rankForAdmission(ctx context.Context, policy SchedulingPolicy, req Request, candidates []Candidate) ([]Candidate, AttemptResult, time.Duration, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var start time.Time
	for {
		if err := ctx.Err(); err != nil {
			return nil, AttemptResult{}, 0, err
		}
		ranked := r.rankLocked(policy, &req, candidates)
		var waited time.Duration
		if !start.IsZero() {
			waited = time.Since(start)
		}
		if len(ranked) > 0 || policy.Revision < r.revision || policy.Strategy.Validate() != nil {
			return ranked, AttemptResult{}, waited, nil
		}
		failure, concurrent := r.capacityLocked(candidates)
		remaining := admissionWindow - waited
		delay := failure.Outcome.RetryAfter
		if remaining <= 0 || (!concurrent && (failure.Status != http.StatusTooManyRequests || delay <= 0 || delay > remaining)) {
			return nil, failure, waited, nil
		}
		if start.IsZero() {
			if r.waiting >= maxWaiters {
				return nil, failure, 0, nil
			}
			start = time.Now()
			r.waiting++
			defer func() { r.waiting-- }()
		}
		var released <-chan struct{}
		if concurrent {
			if r.released == nil {
				r.released = make(chan struct{})
			}
			released = r.released
		}
		r.mu.Unlock()
		timer := time.NewTimer(min(delay, remaining))
		select {
		case <-ctx.Done():
		case <-released:
		case <-timer.C:
		}
		timer.Stop()
		r.mu.Lock()
	}
}

// hasAvailable 判断本轮剩余目标是否可立即接手，实际出站仍需复核凭据并原子准入。
func (r *Runtime) hasAvailable(candidates []Candidate) bool {
	for _, c := range candidates {
		if r.UnavailableReason(c) == nil {
			return true
		}
	}
	return false
}

// admissionFailure 处理排序后名额被其他请求抢占的情况。若名额已再次释放，不虚构等待期限。
func (r *Runtime) admissionFailure(candidates []Candidate) AttemptResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	failure, _ := r.capacityLocked(candidates)
	if failure.Status == 0 {
		failure.Status = http.StatusServiceUnavailable
	}
	return failure
}
