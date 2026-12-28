package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// saveAndRefreshProviderAccount 保存配置后显式同步余额及复用连接的自动 Key，再读取本地结果。
func saveAndRefreshProviderAccount(a *Accounts, ctx context.Context, id string, draft ProviderAccountDraft) (ProviderAccount, error) {
	if _, err := a.SaveProviderAccount(ctx, id, draft); err != nil {
		return ProviderAccount{}, err
	}
	a.SyncProviderAccounts(ctx, id, true, true)
	return a.ProviderAccount(ctx, id)
}

// sub2APIStub 提供可控的 Sub2API 协议 HTTP 桩，记录各接口请求次数并支持轮换令牌。
type sub2APIStub struct {
	mu sync.Mutex
	// balance、points 为 auth/me 返回金额；items/groups/rates 为目录与倍率响应。
	balance, points                 float64
	hasCash, hasPoints              bool
	items                           []map[string]any
	groups                          []map[string]any
	rates                           map[string]any
	rotatedRT                       string // 非空时每次续期返回该新令牌作为后续必须使用的凭据
	currentRT                       string // 当前上游要求的输入令牌
	accessToken                     string
	failAuth, failBalance           bool
	failKeys, failGroups, failRates bool
	subFail                         bool

	refreshes, meCalls, subCalls, keyCalls, groupCalls, rateCalls atomic.Int32
}

func newSub2APIStub() *sub2APIStub {
	return &sub2APIStub{
		balance: 12, points: 3, hasCash: true, hasPoints: true,
		rates: map[string]any{}, currentRT: "fixture-rt-0",
	}
}

func (st *sub2APIStub) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/auth/refresh":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if st.failAuth || (st.currentRT != "" && body["refresh_token"] != st.currentRT) {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"code":401}`)
				return
			}
			st.refreshes.Add(1)
			acc := fmt.Sprintf("fixture-access-%d", st.refreshes.Load())
			st.accessToken = acc
			rt := st.currentRT
			if st.rotatedRT != "" {
				rt = st.rotatedRT
				st.currentRT = rt
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"access_token": acc, "refresh_token": rt}})
		case "/api/v1/auth/me":
			st.meCalls.Add(1)
			if st.failBalance || r.Header.Get("Authorization") != "Bearer "+st.accessToken {
				w.WriteHeader(503)
				return
			}
			d := map[string]any{}
			if st.hasCash {
				d["balance"] = st.balance
			}
			if st.hasPoints {
				d["points"] = st.points
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": d})
		case "/api/v1/subscriptions/summary":
			st.subCalls.Add(1)
			if st.subFail {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"subscriptions":[]}}`)
		case "/api/v1/keys":
			st.keyCalls.Add(1)
			if st.failKeys {
				w.WriteHeader(503)
				return
			}
			items := st.items
			if items == nil {
				items = []map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"total": len(items), "items": items}})
		case "/api/v1/groups/available":
			st.groupCalls.Add(1)
			if st.failGroups {
				w.WriteHeader(503)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": st.groups})
		case "/api/v1/groups/rates":
			st.rateCalls.Add(1)
			if st.failRates {
				w.WriteHeader(503)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": st.rates})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (st *sub2APIStub) setItems(items []map[string]any, groups []map[string]any, rates map[string]any) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.items, st.groups, st.rates = items, groups, rates
}

func (st *sub2APIStub) setBalance(cash, points float64, hasCash, hasPoints bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.balance, st.points, st.hasCash, st.hasPoints = cash, points, hasCash, hasPoints
}

// waitForKeyQuery 轮询本地 Key 查询状态直到满足条件或超时，用于观察异步同步结果。
func waitForKeyQuery(t *testing.T, a *Accounts, id string, ok func(ProviderKeyQuery) bool) ProviderKeyQuery {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		q, err := a.ProviderKeyQuery(context.Background(), id)
		if err == nil && ok(q) {
			return q
		}
		time.Sleep(20 * time.Millisecond)
	}
	q, err := a.ProviderKeyQuery(context.Background(), id)
	if err != nil {
		t.Fatalf("读取 Key 查询状态失败: %v", err)
	}
	t.Fatalf("等待异步 Key 同步状态超时: %+v", q)
	return q
}

func strPtr(s string) *string { return &s }

// customReq 记录自定义余额接口收到的请求摘要。
type customReq struct {
	method, auth, body string
}

// newCustomBalanceServer 返回按响应函数生成 JSON 的自定义测试服务器。
func newCustomBalanceServer(t *testing.T, respond func(*customReq) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		code, body := respond(&customReq{method: r.Method, auth: r.Header.Get("Authorization"), body: string(bodyBytes)})
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const (
	secretFixtureOne = "sk-wanted-full-secret"
	secretFixtureTwo = "sk-other-full-secret"
)
