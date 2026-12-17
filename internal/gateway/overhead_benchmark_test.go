package gateway_test

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/app"
	"github.com/CodeZen-Lizhi/vela/internal/credentials"
	"github.com/CodeZen-Lizhi/vela/internal/gateway"
	"github.com/CodeZen-Lizhi/vela/internal/models"
	"github.com/CodeZen-Lizhi/vela/internal/providers"
	"github.com/CodeZen-Lizhi/vela/internal/records"
	"github.com/CodeZen-Lizhi/vela/internal/scheduling"
)

const (
	// benchGatewayKey 是压测网关独占的访问密钥，不读取用户配置。
	benchGatewayKey = "bench-gateway-key"
	// benchModelID 是压测模型在本地目录中的统一模型名。
	benchModelID = "bench-model"
	// benchChatResponse 是普通响应的最小完整形态，含用量字段以触发结算路径。
	benchChatResponse = `{"id":"chatcmpl-bench","object":"chat.completion","created":1,"model":"bench-model","choices":[{"index":0,"message":{"role":"assistant","content":"Hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":1,"total_tokens":9}}`
	// benchStreamResponse 是带终态和用量的流式响应，覆盖采集与结算路径。
	benchStreamResponse = "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hello\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":1,\"total_tokens\":9}}\n\ndata: [DONE]\n\n"
)

// benchMode 标识压测覆盖的装配层级，从直连上游到生产默认的请求记录加正文归档。
type benchMode int

const (
	// benchModeDirect 直连本机 mock 上游，不含网关，作为客户端与回环基线。
	benchModeDirect benchMode = iota
	// benchModeBare 经过真实网关与调度，不挂请求记录，仍保留调度健康度落库。
	benchModeBare
	// benchModeRecords 在网关与调度上挂请求记录，不启用独立正文归档。
	benchModeRecords
	// benchModeDetails 是生产默认形态：请求记录加独立正文归档。
	benchModeDetails
)

// String 返回压测结果中使用的层级名称。
func (m benchMode) String() string {
	switch m {
	case benchModeDirect:
		return "direct"
	case benchModeBare:
		return "gateway-no-records"
	case benchModeRecords:
		return "records"
	case benchModeDetails:
		return "records-details"
	default:
		return "unknown"
	}
}

// BenchmarkGatewayRequestOverhead 测量 1/5/20 并发下单请求从直连到默认装配各层的延迟与吞吐。
// 上游是本机即时返回的 mock，因此过网关的延迟基本就是网关自身开销；直连 mock 提供客户端与回环基线。
// 运行：go test ./internal/gateway -run '^$' -bench BenchmarkGatewayRequestOverhead -benchtime=300x -count=1
func BenchmarkGatewayRequestOverhead(b *testing.B) {
	for _, stream := range []bool{false, true} {
		modality := "chat"
		if stream {
			modality = "chat-sse"
		}
		for _, mode := range []benchMode{benchModeDirect, benchModeBare, benchModeRecords, benchModeDetails} {
			for _, concurrency := range []int{1, 5, 20} {
				name := fmt.Sprintf("%s/%s/c%d", modality, mode, concurrency)
				b.Run(name, func(b *testing.B) {
					runBenchmarkLoad(b, stream, mode, concurrency)
				})
			}
		}
	}
}

// runBenchmarkLoad 以指定并发跑完 b.N 次请求并报告延迟分位数与吞吐，不包含装配和预热时间。
func runBenchmarkLoad(b *testing.B, stream bool, mode benchMode, concurrency int) {
	b.Helper()
	upstream := newBenchUpstream(stream)
	defer upstream.Close()
	endpoint, gatewayAuth := upstream.URL+"/v1/chat/completions", ""
	if mode != benchModeDirect {
		var cleanup func()
		endpoint, cleanup = newBenchGateway(b, upstream.URL, mode)
		if cleanup == nil {
			return
		}
		defer cleanup()
		gatewayAuth = benchGatewayKey
	}
	body := fmt.Sprintf(`{"model":%q,"stream":false,"messages":[{"role":"user","content":"Hello"}]}`, benchModelID)
	if stream {
		body = fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"Hello"}]}`, benchModelID)
	}
	client := defaultBenchClient(concurrency)
	defer client.CloseIdleConnections()
	// 每个并发先发一条预热请求，建立长连接后再开始计时。
	if err := warmBenchConnections(client, endpoint, body, gatewayAuth, concurrency); err != nil {
		b.Fatal(err)
	}

	var remaining sync.WaitGroup
	remaining.Add(concurrency)
	var budget int64 = int64(b.N)
	latencies := make([][]time.Duration, concurrency)
	var mu sync.Mutex
	var firstErr error
	b.ResetTimer()
	start := time.Now()
	for worker := 0; worker < concurrency; worker++ {
		go func(worker int) {
			defer remaining.Done()
			local := make([]time.Duration, 0, b.N/concurrency+1)
			for {
				if left := atomic.AddInt64(&budget, -1); left < 0 {
					break
				}
				elapsed, err := benchRequest(client, endpoint, body, gatewayAuth)
				if err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
				local = append(local, elapsed)
			}
			latencies[worker] = local
		}(worker)
	}
	remaining.Wait()
	elapsed := time.Since(start)
	b.StopTimer()
	if firstErr != nil {
		b.Fatal(firstErr)
	}
	total := 0
	for _, part := range latencies {
		total += len(part)
	}
	if total != b.N {
		b.Fatalf("记录延迟数 %d 与迭代数 %d 不一致", total, b.N)
	}
	all := make([]time.Duration, 0, total)
	var sum time.Duration
	for _, part := range latencies {
		for _, d := range part {
			all = append(all, d)
			sum += d
		}
	}
	slices.Sort(all)
	// 默认 ns/op 是吞吐归一后的墙钟时间，并发大于一时不是单请求延迟，改用分位数表达。
	b.ReportMetric(0, "ns/op")
	b.ReportMetric(sum.Seconds()*1000/float64(total), "avg-ms")
	b.ReportMetric(benchPercentile(all, 0.50).Seconds()*1000, "p50-ms")
	b.ReportMetric(benchPercentile(all, 0.95).Seconds()*1000, "p95-ms")
	b.ReportMetric(benchPercentile(all, 0.99).Seconds()*1000, "p99-ms")
	b.ReportMetric(float64(b.N)/elapsed.Seconds(), "req/s")
}

// newBenchUpstream 返回按模态即时应答的本机 mock 上游，只读取并丢弃请求正文。
func newBenchUpstream(stream bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, benchStreamResponse)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, benchChatResponse)
	}))
}

// defaultBenchClient 创建只复用本机长连接的压测客户端，关闭自动压缩避免额外请求头。
func defaultBenchClient(concurrency int) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        concurrency,
		MaxIdleConnsPerHost: concurrency,
		MaxConnsPerHost:     concurrency,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}}
}

// warmBenchConnections 并发预发与最终并发同数的请求，使连接池先建立好长连接。
func warmBenchConnections(client *http.Client, endpoint, body, auth string, concurrency int) error {
	var wait sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for i := 0; i < concurrency; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := benchRequest(client, endpoint, body, auth)
			if err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		}()
	}
	wait.Wait()
	return firstErr
}

// benchRequest 发出一次完整请求并读完响应体，返回从发起到读完的耗时。
func benchRequest(client *http.Client, endpoint, body, auth string) (time.Duration, error) {
	start := time.Now()
	request, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	if auth != "" {
		request.Header.Set("Authorization", "Bearer "+auth)
	}
	response, err := client.Do(request)
	if err != nil {
		return time.Since(start), err
	}
	_, readErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	elapsed := time.Since(start)
	if readErr != nil {
		return elapsed, readErr
	}
	if closeErr != nil {
		return elapsed, closeErr
	}
	if response.StatusCode != http.StatusOK {
		return elapsed, fmt.Errorf("请求返回状态 %d", response.StatusCode)
	}
	return elapsed, nil
}

// newBenchGateway 按生产装配启动真实网关、调度和存储，返回客户端入口与逆序释放函数。
// 首次装配失败时已释放全部资源并返回 nil，调用方需配合 testing.B 的失败状态结束压测。
func newBenchGateway(b *testing.B, upstream string, mode benchMode) (string, func()) {
	b.Helper()
	ctx := context.Background()
	dir := b.TempDir()
	var closers []func()
	cleanup := func() {
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	fail := func(err error) (string, func()) {
		cleanup()
		b.Fatal(err)
		return "", nil
	}
	catalog, err := models.Open(filepath.Join(dir, "vela.sqlite"), http.DefaultClient, upstream)
	if err != nil {
		return fail(err)
	}
	closers = append(closers, func() {
		if err := catalog.Close(); err != nil {
			b.Error(err)
		}
	})
	model, err := catalog.Create(ctx, models.Create{ModelID: benchModelID, Name: "Bench", Kind: "chat"})
	if err != nil {
		return fail(err)
	}
	secrets, err := credentials.New(dir, nil)
	if err != nil {
		return fail(err)
	}
	vendors, err := providers.New(catalog.DB(), &lifecycleKeys{}, secrets)
	if err != nil {
		return fail(err)
	}
	if err := vendors.InitModels(); err != nil {
		return fail(err)
	}
	provider, err := vendors.Create(ctx, providers.ProviderDraft{Name: "Bench", URL: upstream, Request: providers.RequestPolicy{Attempts: 1, Proxy: providers.ProxyChoice{Mode: providers.ProxyDirect}}})
	if err != nil {
		return fail(err)
	}
	multiplier := 1.0
	if _, err := vendors.CreateKey(ctx, provider.ID, providers.ProviderKeyDraft{Name: "Bench", Secret: "{{API_KEY_5i6ytbobbysalvhm}}", Multiplier: &multiplier, CacheMinutes: 5, ProbeMinutes: 10, Proxy: providers.ProxyChoice{Mode: providers.ProxyProvider}}); err != nil {
		return fail(err)
	}
	if err := vendors.SaveModels(ctx, provider.ID, providers.ProviderModelsDraft{ModelIDs: []string{model.ID}}); err != nil {
		return fail(err)
	}
	policy, err := scheduling.New(catalog.DB())
	if err != nil {
		return fail(err)
	}
	var history *records.Store
	switch mode {
	case benchModeRecords:
		history, err = records.New(catalog.DB())
	case benchModeDetails:
		history, err = records.NewWithDetails(catalog.DB(), filepath.Join(dir, "details"))
	}
	if err != nil {
		return fail(err)
	}
	var execution *app.SchedulingExecution
	if history != nil {
		execution, err = app.NewSchedulingExecution(ctx, policy, vendors, catalog, history)
	} else {
		execution, err = app.NewSchedulingExecution(ctx, policy, vendors, catalog)
	}
	if err != nil {
		return fail(err)
	}
	closers = append(closers, execution.Close)
	server := gateway.New(catalog, execution.Executor)
	server.SetAccessKey(benchGatewayKey)
	port, err := freeBenchPort()
	if err != nil {
		return fail(err)
	}
	if err := server.Listen(ctx, port); err != nil {
		return fail(err)
	}
	closers = append(closers, func() {
		if err := server.Close(context.Background()); err != nil {
			b.Error(err)
		}
	})
	return fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", port), cleanup
}

// freeBenchPort 通过真实内核绑定挑选可用本机端口，不改用固定端口避免环境冲突。
func freeBenchPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, err
	}
	return port, nil
}

// benchPercentile 返回升序样本的最近秩分位数，空样本返回零。
func benchPercentile(sorted []time.Duration, quantile float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	index := int(math.Ceil(quantile*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}
