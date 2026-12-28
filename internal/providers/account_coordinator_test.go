package providers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestCoordinatorSharedLimitAndPriority 阻塞所有名额，验证不同入口共享并发上限、主动优先、合并及退出取消。
func TestCoordinatorSharedLimitAndPriority(t *testing.T) {
	started := make(chan string, maxConcurrentProviders+5)
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		started <- r.URL.Path
		select {
		case <-release:
			fmt.Fprint(w, `{"balance":2}`)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	a, p := combinedFixture(t, srv.URL)
	defer a.Close()
	ctx := context.Background()
	var ids []string
	for i := 0; i < maxConcurrentProviders+2; i++ {
		if i > 0 {
			var err error
			p, err = a.store.Create(ctx, validDraft(fmt.Sprintf("site%d", i)))
			if err != nil {
				t.Fatal(err)
			}
		}
		ids = append(ids, p.ID)
		if _, err := a.SaveProviderAccount(ctx, p.ID, ProviderAccountDraft{Config: QueryConfig{Mode: "custom", URL: fmt.Sprintf("%s/%d", srv.URL, i), Method: "GET", BalancePath: "balance"}}); err != nil {
			t.Fatal(err)
		}
	}
	request := func(i int, manual bool) *providerRun {
		w := newSyncWork(manual)
		w.addProviderBalance(ids[i])
		return a.schedule(w, true, false)[0]
	}
	next := func() string {
		t.Helper()
		select {
		case path := <-started:
			return path
		case <-time.After(3 * time.Second):
			t.Fatal("未收到请求")
			return ""
		}
	}
	var first *providerRun
	for i := 0; i < maxConcurrentProviders; i++ {
		r := request(i, false)
		if i == 0 {
			first = r
		}
		next()
	}
	if request(0, true) != first {
		t.Fatal("未复用同范围在途请求")
	}
	waiting := request(maxConcurrentProviders, false)
	request(maxConcurrentProviders+1, true)
	c := a.coordinator()
	c.mu.Lock()
	active, queued := len(c.active), len(c.queue)
	c.mu.Unlock()
	if active != maxConcurrentProviders || queued != 2 {
		t.Fatalf("实际并发 %d，排队 %d", active, queued)
	}
	release <- struct{}{}
	if got := next(); got != fmt.Sprintf("/%d", maxConcurrentProviders+1) {
		t.Fatalf("未优先调度主动请求: %s", got)
	}
	a.Close()
	select {
	case <-waiting.done:
	default:
		t.Fatal("关闭时未释放等待任务")
	}
	if calls.Load() != maxConcurrentProviders+1 {
		t.Fatalf("关闭后仍发出请求: %d", calls.Load())
	}
}

// TestCoordinatorScopeMerge 验证单 Key 扩大到全量时补跑排除项、静默边界及变更触发补查。
func TestCoordinatorScopeMerge(t *testing.T) {
	const id = "p"
	r := &providerRun{id: id, work: newSyncWork(false), manual: newSyncWork(false), dirty: map[string]bool{}}
	r.work.addProviderKeys(id, []string{"k"})
	all := newSyncWork(true)
	all.addAll([]string{id}, true, true)
	covered, rest := r.splitScope(id, all)
	if !covered.keys[id]["k"] || !keyExcluded(rest.keys[id], "k") || !rest.balance[id] || !coversKey(rest.keys[id], "other") {
		t.Fatal("补跑范围有误")
	}
	r.attachLocked(covered, false)
	if r.manual.includesFailure(ProviderSyncFailure{ProviderID: id, Label: "账户余额"}) || !r.manual.includesFailure(ProviderSyncFailure{ProviderID: id, KeyID: "k"}) {
		t.Fatal("非主动范围产生了可见失败")
	}
	r.dirty["k"] = true
	_, again := r.splitScope(id, all)
	mergeScope(rest, again, id)
	if !coversKey(rest.keys[id], "k") {
		t.Fatal("变更后的 Key 未补查")
	}
}
