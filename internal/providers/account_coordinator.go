package providers

import (
	"context"
	"maps"
	"slices"
	"sort"
	"sync"
)

// providerRun 只处理一个供应商。开始后 work 固定，后来的主动请求只提升对应范围的反馈等级。
type providerRun struct {
	id      string
	work    *syncWork
	manual  *syncWork // 升级为主动查询的范围，与 work 分离以保留后台静默语义
	done    chan struct{}
	cancel  context.CancelFunc
	report  ProviderSyncReport
	waiters int             // 等待本轮结果的同步调用数
	notify  bool            // 是否有无需等待、由事件反馈的异步请求
	stale   bool            // 配置已变或已请求取消，不再接受新请求复用
	dirty   map[string]bool // 在途期间变更过查询配置的 Key
}

// coordinatorState 在同一把短锁内协调所有入口。锁内不访问数据库、网络或通知回调。
type coordinatorState struct {
	mu     sync.Mutex
	active map[string]*providerRun // 已取得并发名额的任务
	queue  []*providerRun          // 等待名额的任务，同一供应商只保留一个
	closed bool
	wg     sync.WaitGroup
}

// coordinator 惰性创建账户服务唯一的调度器。
func (a *Accounts) coordinator() *coordinatorState {
	a.coordInitMu.Lock()
	defer a.coordInitMu.Unlock()
	if a.coord == nil {
		a.coord = &coordinatorState{active: make(map[string]*providerRun)}
	}
	return a.coord
}

// Close 禁止后续提交、唤醒排队调用并等待在途写回与通知结束。
func (a *Accounts) Close() {
	c := a.coordinator()
	c.mu.Lock()
	c.closed = true
	for _, r := range c.active {
		r.cancel()
	}
	for _, r := range c.queue {
		close(r.done)
	}
	c.queue = nil
	c.mu.Unlock()
	c.wg.Wait()
}

// invalidateProviderSync 在默认连接变更时使旧任务不再接收新请求；排队任务会按最新配置执行。
func (a *Accounts) invalidateProviderSync(id string) {
	c := a.coordinator()
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.active[id]; r != nil {
		r.stale = true
	}
}

// enqueueProviderSync 由 Key 配置变更触发。相关 Key 的在途请求可能已使用旧密钥或旧来源，必须补查。
func (a *Accounts) enqueueProviderSync(id string, balance, allKeys bool, ids []string, manual bool) {
	w := newSyncWork(manual)
	if balance {
		w.addProviderBalance(id)
	}
	if allKeys {
		w.addProviderKeys(id, nil)
	} else if len(ids) > 0 {
		w.addProviderKeys(id, ids)
	}
	a.schedule(w, true, true)
}

// submitProviderWork 非阻塞投递保存并同步请求。
func (a *Accounts) submitProviderWork(work *syncWork) { a.schedule(work, true, false) }

// keyExcluded 全量补跑用显式 false 排除上一轮已覆盖的 Key。
func keyExcluded(set map[string]bool, id string) bool { v, ok := set[id]; return ok && !v }

// coversKey 判断任务是否包含该 Key，包含全量任务的排除项。
func coversKey(set map[string]bool, id string) bool {
	return set[id] || set[""] && !keyExcluded(set, id)
}

// splitScope 将请求划分为运行中已覆盖和需要补跑的范围，配置变更后的任务不复用过期结果。
func (r *providerRun) splitScope(id string, request *syncWork) (*syncWork, *syncWork) {
	covered, rest := newSyncWork(request.manual), newSyncWork(request.manual)
	if request.balance[id] {
		if r != nil && !r.stale && r.work.balance[id] {
			covered.addProviderBalance(id)
		} else {
			rest.addProviderBalance(id)
		}
	}
	set := request.keys[id]
	if len(set) == 0 {
		return covered, rest
	}
	if r == nil || r.stale {
		rest.keys[id] = set
		return covered, rest
	}
	active := r.work.keys[id]
	if set[""] && active[""] {
		covered.addProviderKeys(id, nil)
		for kid := range active {
			if keyExcluded(active, kid) {
				rest.addProviderKeys(id, []string{kid})
			}
		}
		for kid := range r.dirty {
			rest.addProviderKeys(id, []string{kid})
		}
	} else if set[""] {
		rest.addProviderKeys(id, nil)
		for kid := range active {
			if !r.dirty[kid] {
				covered.addProviderKeys(id, []string{kid})
				rest.keys[id][kid] = false
			}
		}
	} else {
		for kid := range set {
			if coversKey(active, kid) && !r.dirty[kid] {
				covered.addProviderKeys(id, []string{kid})
			} else {
				rest.addProviderKeys(id, []string{kid})
			}
		}
	}
	return covered, rest
}

// mergeScope 合并同一运行期产生的补跑任务，全量范围保留共同排除项。
func mergeScope(w, part *syncWork, id string) {
	if part.balance[id] {
		w.addProviderBalance(id)
	}
	keys := part.keys[id]
	if len(keys) == 0 {
		return
	}
	prev := w.keys[id]
	if prev == nil {
		w.keys[id] = maps.Clone(keys)
		return
	}
	if keys[""] {
		prev, keys = maps.Clone(keys), prev
		w.keys[id] = prev
	}
	for kid, v := range keys {
		if v {
			prev[kid] = true
		}
	}
}

// attachLocked 关联等待方并记录该请求有权展示的失败范围。
func (r *providerRun) attachLocked(part *syncWork, async bool) {
	if part.manual {
		mergeScope(r.manual, part, r.id)
		r.manual.manual = true
	}
	if async {
		r.notify = true
	} else {
		r.waiters++
	}
}

// schedule 把定时、手动及保存后的任务送入同一队列。每个供应商至多有一轮运行和一轮补跑。
func (a *Accounts) schedule(w *syncWork, async, changedKeys bool) []*providerRun {
	c := a.coordinator()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	ids := make([]string, 0, len(w.keys)+len(w.balance))
	for id := range w.balance {
		ids = append(ids, id)
	}
	for id := range w.keys {
		if !w.balance[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var runs []*providerRun
	pending := make(map[string]*providerRun, len(c.queue)+len(ids))
	for _, r := range c.queue {
		pending[r.id] = r
	}
	for _, id := range ids {
		r := c.active[id]
		if changedKeys && r != nil {
			for kid := range w.keys[id] {
				if kid == "" {
					r.stale = true
				} else {
					r.dirty[kid] = true
				}
			}
		}
		covered, rest := r.splitScope(id, w)
		if covered.balance[id] || len(covered.keys[id]) > 0 {
			r.attachLocked(covered, async)
			runs = append(runs, r)
		}
		if !rest.balance[id] && len(rest.keys[id]) == 0 {
			continue
		}
		next := pending[id]
		if next == nil {
			next = &providerRun{id: id, work: newSyncWork(false), manual: newSyncWork(false), done: make(chan struct{}), dirty: map[string]bool{}}
			c.queue = append(c.queue, next)
		}
		mergeScope(next.work, rest, id)
		next.attachLocked(rest, async)
		runs = append(runs, next)
	}
	a.dispatchLocked(c)
	return runs
}

// dispatchLocked 仅为取得全局名额的任务创建协程。手动请求优先，同优先级按入队顺序调度。
func (a *Accounts) dispatchLocked(c *coordinatorState) {
	for !c.closed && len(c.active) < maxConcurrentProviders {
		idx := -1
		for i, r := range c.queue {
			if c.active[r.id] != nil {
				continue
			}
			if idx < 0 {
				idx = i
			}
			if r.manual.manual {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		r := c.queue[idx]
		c.queue = slices.Delete(c.queue, idx, idx+1)
		c.active[r.id] = r
		ctx, cancel := context.WithTimeout(context.Background(), providerSyncTimeout)
		r.cancel = cancel
		c.wg.Add(1)
		go a.runScheduled(ctx, c, r)
	}
}

// runScheduled 运行时按字段读取主动范围，避免后台刷新被无关主动操作升级为可见错误。
func (a *Accounts) runScheduled(ctx context.Context, c *coordinatorState, r *providerRun) {
	defer c.wg.Done()
	ctx = context.WithValue(ctx, silentRefreshKey{}, func(kid string) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if kid == "" {
			return !r.manual.balance[r.id]
		}
		return !coversKey(r.manual.keys[r.id], kid)
	})
	n, fails := a.syncOneProvider(ctx, r.id, r.work)
	if ctx.Err() == context.DeadlineExceeded {
		fails = append(fails, ProviderSyncFailure{ProviderID: r.id, Label: "账户同步", Error: "同步超时"})
	}
	r.cancel()
	c.mu.Lock()
	r.report = ProviderSyncReport{Updated: n}
	for _, f := range fails {
		if r.manual.includesFailure(f) {
			r.report.Failures = append(r.report.Failures, f)
		}
	}
	delete(c.active, r.id)
	close(r.done)
	notify := !c.closed && r.notify
	a.dispatchLocked(c)
	c.mu.Unlock()
	if notify {
		a.notifySyncDone(r.manual.manual, r.report)
	}
}

// includesFailure 只向主动请求报告自身范围内的错误，避免合并任务泄漏后台失败。
func (w *syncWork) includesFailure(f ProviderSyncFailure) bool {
	if !w.manual {
		return false
	}
	if f.KeyID != "" {
		return coversKey(w.keys[f.ProviderID], f.KeyID)
	}
	switch f.Label {
	case "账户余额":
		return w.balance[f.ProviderID]
	case "Key 信息", "Key 凭据":
		return len(w.keys[f.ProviderID]) > 0
	default:
		return true
	}
}

// waitSync 等待共享任务，调用者取消只撤销其自身需求，无其他订阅者时再取消网络操作。
func (a *Accounts) waitSync(ctx context.Context, w *syncWork) ProviderSyncReport {
	rep := ProviderSyncReport{Failures: []ProviderSyncFailure{}}
	if ctx.Err() != nil {
		return rep
	}
	runs := a.schedule(w, false, false)
	for i, r := range runs {
		select {
		case <-r.done:
			rep.Updated += r.report.Updated
			for _, f := range r.report.Failures {
				if !w.includesFailure(f) {
					continue
				}
				rep.Failures = append(rep.Failures, f)
			}
		case <-ctx.Done():
			c := a.coordinator()
			c.mu.Lock()
			for _, p := range runs[i:] {
				p.waiters--
				if p.waiters > 0 || p.notify {
					continue
				}
				if p.cancel != nil {
					p.stale = true
					p.cancel()
				} else {
					for j, q := range c.queue {
						if q == p {
							c.queue = slices.Delete(c.queue, j, j+1)
							break
						}
					}
				}
			}
			c.mu.Unlock()
			return rep
		}
	}
	return rep
}

// notifySyncDone 在异步同步结束后通知前端批量重读本地，主动任务附带失败汇总。
func (a *Accounts) notifySyncDone(manual bool, rep ProviderSyncReport) {
	if manual && a.OnSyncNotice != nil {
		a.OnSyncNotice(ProviderRefreshNotice{Manual: true, Report: rep})
	} else if a.OnBackgroundRefresh != nil {
		a.OnBackgroundRefresh()
	}
}

// allProviderIDs 列出本轮刷新涉及的供应商。
func (a *Accounts) allProviderIDs(ctx context.Context) ([]string, error) {
	rows, err := a.store.db.QueryContext(ctx, "SELECT id FROM providers ORDER BY seq")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// syncNow 按供应商和范围提交并等待本轮结果，整批只发一次重读通知。
func (a *Accounts) syncNow(ctx context.Context, id string, balance, keys, manual bool) ProviderSyncReport {
	w := newSyncWork(manual)
	ids := []string{id}
	if id == "" {
		var err error
		ids, err = a.allProviderIDs(ctx)
		if err != nil {
			return ProviderSyncReport{Failures: []ProviderSyncFailure{{Label: "供应商列表", Error: "读取供应商列表失败"}}}
		}
	}
	w.addAll(ids, balance, keys)
	rep := a.waitSync(ctx, w)
	if ctx.Err() == nil && a.OnBackgroundRefresh != nil {
		a.OnBackgroundRefresh()
	}
	return rep
}

// syncNowWork 等待单 Key 等指定范围完成并按需通知宿主。
func (a *Accounts) syncNowWork(ctx context.Context, w *syncWork, notify bool) ProviderSyncReport {
	rep := a.waitSync(ctx, w)
	if notify && ctx.Err() == nil {
		a.notifySyncDone(w.manual, rep)
	}
	return rep
}

// affectedKeysForAccountChange 判断默认账户变更是否需要同步跟随的 Key。
func affectedKeysForAccountChange(old, next QueryConfig) bool {
	return old.Mode != next.Mode || old.BaseURL != next.BaseURL || old.RefreshToken != next.RefreshToken || old.Method != next.Method || old.URL != next.URL || old.Headers != next.Headers || old.Body != next.Body
}
