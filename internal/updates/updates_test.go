package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeBackend 隔离不可控网络与系统重启；状态机仍执行真实管理器。
type fakeBackend struct {
	release       *Release
	checkError    error
	downloadError error
	started       chan struct{}
	finish        chan struct{}
	checks        atomic.Int32
	downloads     atomic.Int32
	restarts      atomic.Int32
}

// Enabled 测试宿主具有可写安装位置。
func (b *fakeBackend) Enabled() bool { return true }

// Check 返回受控发布结果，统计是否重复查询。
func (b *fakeBackend) Check(context.Context) (*Release, error) {
	b.checks.Add(1)
	return b.release, b.checkError
}

// Download 阻塞到完成或取消，报告真实状态机可见的进度。
func (b *fakeBackend) Download(ctx context.Context, progress func(int64, int64)) error {
	b.downloads.Add(1)
	progress(50, 100)
	close(b.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.finish:
		return b.downloadError
	}
}

// Restart 记录实际进入重启契约的次数，不结束测试进程。
func (b *fakeBackend) Restart() error { b.restarts.Add(1); return nil }

// automaticBackend 允许后台检查阻塞、失败或返回新版本，并记录没有被自动下载或重启。
type automaticBackend struct {
	mu         sync.Mutex
	release    *Release
	checkError error
	started    chan struct{}
	finish     chan struct{}
	checks     atomic.Int32
	downloads  atomic.Int32
	restarts   atomic.Int32
}

// Enabled 使自动检查进入与正式桌面构建相同的状态机。
func (b *automaticBackend) Enabled() bool { return true }

// Check 报告已开始并等待受控完成，不访问网络。
func (b *automaticBackend) Check(ctx context.Context) (*Release, error) {
	b.checks.Add(1)
	b.mu.Lock()
	started, finish := b.started, b.finish
	release, err := b.release, b.checkError
	b.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if finish != nil {
		select {
		case <-finish:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return release, err
}

// Download 记录自动任务是否越过用户确认；后台发现不应调用。
func (b *automaticBackend) Download(context.Context, func(int64, int64)) error {
	b.downloads.Add(1)
	return nil
}

// Restart 记录自动任务是否越过用户确认；后台发现不应调用。
func (b *automaticBackend) Restart() error {
	b.restarts.Add(1)
	return nil
}

// waitPhase 在有界时间内观察异步状态，不复制业务逻辑。
func waitPhase(t *testing.T, m *Manager, phase string) Status {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s := m.Status()
		if s.Phase == phase {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("未进入 %s: %+v", phase, m.Status())
	return Status{}
}

// waitCheckFinished 等待后台检查完成，区分“已进入检查”和“已写入结果”。
func waitCheckFinished(t *testing.T, m *Manager, b *automaticBackend) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if b.checks.Load() > 0 && m.Status().Phase != "checking" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("后台检查未完成: checks=%d state=%+v", b.checks.Load(), m.Status())
}

// waitChecks 等待周期任务实际再次访问更新源。
func waitChecks(t *testing.T, b *automaticBackend, count int32) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if b.checks.Load() >= count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("后台只检查了 %d 次，期望至少 %d 次", b.checks.Load(), count)
}

// TestDownloadRequiresExplicitRestart 验证重复操作不并发、进度保留、下载后不自动重启。
func TestDownloadRequiresExplicitRestart(t *testing.T) {
	b := &fakeBackend{release: &Release{Version: "2.0.0", Notes: "notes"}, started: make(chan struct{}), finish: make(chan struct{})}
	m := New("1.0.0", b)
	defer m.Close()
	if m.Restart() == nil || m.Download() == nil {
		t.Fatal("未检查更新不能下载或重启")
	}
	if s := m.Check(); s.Phase != "available" {
		t.Fatal(s)
	}
	if err := m.Download(); err != nil {
		t.Fatal(err)
	}
	<-b.started
	if m.Download() == nil {
		t.Fatal("不能重复下载")
	}
	m.Check()
	if s := m.Status(); s.Downloaded != 50 || s.Total != 100 {
		t.Fatal(s)
	}
	close(b.finish)
	waitPhase(t, m, "ready")
	if s := m.Check(); s.Phase != "ready" || s.Version != "2.0.0" {
		t.Fatalf("同一版本复查不应破坏已暂存状态: %+v", s)
	}
	if b.restarts.Load() != 0 {
		t.Fatal("完成前自动重启")
	}
	if err := m.Restart(); err != nil {
		t.Fatal(err)
	}
	if m.Restart() == nil || b.restarts.Load() != 1 {
		t.Fatal("重复重启")
	}
}

// TestErrorsAndShutdown 验证检查失败不冒充最新、下载失败可重试、关闭取消在途任务。
func TestErrorsAndShutdown(t *testing.T) {
	b := &fakeBackend{checkError: errors.New("offline"), started: make(chan struct{}), finish: make(chan struct{})}
	m := New("1.0.0", b)
	if s := m.Check(); s.Phase == "latest" || s.Error != "offline" {
		t.Fatal(s)
	}
	b.checkError = nil
	b.release = &Release{Version: "2.0.0"}
	b.downloadError = errors.New("invalid signature")
	m.Check()
	if err := m.Download(); err != nil {
		t.Fatal(err)
	}
	<-b.started
	close(b.finish)
	if s := waitPhase(t, m, "available"); s.Error != "invalid signature" || s.Version != "2.0.0" {
		t.Fatal(s)
	}
	b.started = make(chan struct{})
	b.finish = make(chan struct{})
	b.downloadError = nil
	if err := m.Download(); err != nil {
		t.Fatal(err)
	}
	<-b.started
	m.Close()
	if m.Download() == nil || m.Restart() == nil {
		t.Fatal("关闭后仍可操作")
	}
}

// TestLastSuccessfulCheck 验证首次成功前无时间，手动与自动失败都保留上次成功时间。
func TestLastSuccessfulCheck(t *testing.T) {
	b := &fakeBackend{}
	m := New("1.0.0", b)
	defer m.Close()
	if automaticInterval != 15*time.Minute || m.Status().LastCheckedAt != 0 {
		t.Fatal(automaticInterval, m.Status())
	}
	checked := m.Check().LastCheckedAt
	if checked <= 0 {
		t.Fatal(m.Status())
	}
	b.checkError = errors.New("offline")
	for _, manual := range []bool{false, true} {
		if state := m.check(manual); state.LastCheckedAt != checked {
			t.Fatal(state)
		}
	}
}

// TestNoNewRelease 只有成功检查且没有更新时才展示 latest。
func TestNoNewRelease(t *testing.T) {
	m := New("1.0.0", &fakeBackend{})
	defer m.Close()
	if state := m.Check(); state.Phase != "latest" || state.Error != "" || state.Version != "" {
		t.Fatal(state)
	}
}

// TestAutomaticCheckDiscoversUpdateWithoutDownload 验证后台只发现版本，且在 available 状态下持续复查更高版本而不自动下载或重启。
func TestAutomaticCheckDiscoversUpdateWithoutDownload(t *testing.T) {
	b := &automaticBackend{release: &Release{Version: "2.0.0", Notes: "V1 notes"}}
	m := New("1.0.0", b)
	defer m.Close()
	m.startAutomatic(time.Millisecond, 15*time.Millisecond)
	state := waitPhase(t, m, "available")
	if state.LastCheckedAt <= 0 || state.Version != "2.0.0" || state.Notes != "V1 notes" {
		t.Fatal(state)
	}
	// 客户端已发现 V1 后，线上又发布 V2；后台周期复查应直接升级为 V2 提示，无需先装 V1。
	b.mu.Lock()
	b.release = &Release{Version: "3.0.0", Notes: "V2 notes"}
	b.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s := m.Status(); s.Phase == "available" && s.Version == "3.0.0" {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	state = m.Status()
	if state.Phase != "available" || state.Version != "3.0.0" || state.Notes != "V2 notes" {
		t.Fatalf("后台复查未发现更高版本: %+v", state)
	}
	if b.downloads.Load() != 0 || b.restarts.Load() != 0 {
		t.Fatalf("后台复查越过下载或重启边界: checks=%d downloads=%d restarts=%d", b.checks.Load(), b.downloads.Load(), b.restarts.Load())
	}
}

// TestRecheckFindsNewerVersionReplacesReady 验证 V1 已下载待重启（ready）后线上发布 V2，复查会直接切换为下载 V2。
func TestRecheckFindsNewerVersionReplacesReady(t *testing.T) {
	b := &fakeBackend{
		release: &Release{Version: "2.0.0", Notes: "V1"},
		started: make(chan struct{}), finish: make(chan struct{}),
	}
	m := New("1.0.0", b)
	defer m.Close()
	if s := m.Check(); s.Phase != "available" || s.Version != "2.0.0" {
		t.Fatal(s)
	}
	if err := m.Download(); err != nil {
		t.Fatal(err)
	}
	<-b.started
	close(b.finish)
	waitPhase(t, m, "ready")

	// 后台复查在 ready 状态下不闪烁 checking，仍保持可用状态。
	b.release = &Release{Version: "3.0.0", Notes: "V2"}
	if s := m.check(false); s.Phase != "available" || s.Version != "3.0.0" || s.Notes != "V2" || s.Checking {
		t.Fatalf("ready 复查发现 V2 后未回到待下载状态: %+v", s)
	}
	// 旧 V1 暂存包不能直接重启；必须下载 V2 后才能重启。
	if err := m.Restart(); err == nil {
		t.Fatal("发现 V2 后仍允许重启到旧暂存版本 V1")
	}
	b.started = make(chan struct{})
	b.finish = make(chan struct{})
	if err := m.Download(); err != nil {
		t.Fatal(err)
	}
	<-b.started
	close(b.finish)
	waitPhase(t, m, "ready")
	if err := m.Restart(); err != nil || b.restarts.Load() != 1 {
		t.Fatalf("下载最新 V2 后重启失败: err=%v restarts=%d", err, b.restarts.Load())
	}
}

// TestRecheckFailurePreservesDiscoveredAndReady 验证 available/ready 下自动复查失败静默保留原状态，手动失败显示原因。
func TestRecheckFailurePreservesDiscoveredAndReady(t *testing.T) {
	b := &automaticBackend{release: &Release{Version: "2.0.0", Notes: "notes"}}
	m := New("1.0.0", b)
	defer m.Close()
	m.Check()
	b.mu.Lock()
	b.checkError = errors.New("offline")
	b.mu.Unlock()
	if s := m.check(false); s.Phase != "available" || s.Version != "2.0.0" || s.Notes != "notes" || s.Error != "" || s.Checking {
		t.Fatalf("后台复查失败覆盖了可用版本: %+v", s)
	}
	if s := m.Check(); s.Phase != "available" || s.Version != "2.0.0" || s.Error != "offline" || s.Checking {
		t.Fatalf("手动复查失败未保留版本或错误原因: %+v", s)
	}
}

// TestCheckIfStaleThrottlesRecentCheck 验证窗口恢复可见触发的节流复查不会在上次成功检查后立即重复请求。
func TestCheckIfStaleThrottlesRecentCheck(t *testing.T) {
	b := &fakeBackend{release: &Release{Version: "2.0.0"}}
	m := New("1.0.0", b)
	defer m.Close()
	m.CheckIfStale()
	first := b.checks.Load()
	if first != 1 {
		t.Fatalf("首次可见检查次数=%d", first)
	}
	m.CheckIfStale()
	if b.checks.Load() != first {
		t.Fatalf("节流窗口内重复发起了检查: %d", b.checks.Load())
	}
	// 手动检查不受节流限制，用户随时可立即检查最新版本。
	m.Check()
	if b.checks.Load() != first+1 {
		t.Fatalf("手动检查被节流拦截: %d", b.checks.Load())
	}
}

// TestDownloadWaitsForInflightRecheck 验证复查在途时点击下载会等待复查完成，下载复查确认的最新版本而非并发覆盖。
func TestDownloadWaitsForInflightRecheck(t *testing.T) {
	b := &automaticBackend{release: &Release{Version: "2.0.0"}}
	m := New("1.0.0", b)
	defer m.Close()
	m.Check()

	// 新一轮复查阻塞在更新源读取，此时更新目标改为 V2。
	b.started = make(chan struct{}, 4)
	b.finish = make(chan struct{})
	b.mu.Lock()
	b.release = &Release{Version: "3.0.0"}
	b.mu.Unlock()
	go m.check(false)
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("复查未开始")
	}
	downloadErr := make(chan error, 1)
	go func() { downloadErr <- m.Download() }()
	close(b.finish)
	if err := <-downloadErr; err != nil {
		t.Fatal(err)
	}
	waitPhase(t, m, "ready")
	if s := m.Status(); s.Version != "3.0.0" {
		t.Fatalf("下载目标未更新为最新复查版本: %+v", s)
	}
}

// TestAutomaticCheckFailureIsSilent 验证网络失败不把后台状态变成可见错误。
func TestAutomaticCheckFailureIsSilent(t *testing.T) {
	b := &automaticBackend{checkError: errors.New("offline")}
	m := New("1.0.0", b)
	defer m.Close()
	m.startAutomatic(time.Millisecond, time.Hour)
	waitCheckFinished(t, m, b)
	if state := m.Status(); state.Phase != "idle" || state.Error != "" {
		t.Fatal(state)
	}
}

// TestManualCheckWaitsForAutomaticCheck 验证手动操作复用在途后台结果，不留下永久检查中状态。
func TestManualCheckWaitsForAutomaticCheck(t *testing.T) {
	b := &automaticBackend{
		release: &Release{Version: "2.0.0"},
		started: make(chan struct{}),
		finish:  make(chan struct{}),
	}
	m := New("1.0.0", b)
	defer m.Close()
	m.startAutomatic(time.Millisecond, time.Hour)
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("后台检查未开始")
	}
	result := make(chan Status, 1)
	go func() { result <- m.Check() }()
	select {
	case state := <-result:
		t.Fatalf("手动检查未等待后台结果: %+v", state)
	case <-time.After(20 * time.Millisecond):
	}
	close(b.finish)
	select {
	case state := <-result:
		if state.Phase != "available" || state.Version != "2.0.0" {
			t.Fatal(state)
		}
	case <-time.After(time.Second):
		t.Fatal("手动检查未返回后台结果")
	}
	if b.checks.Load() != 1 {
		t.Fatalf("并发了 %d 次检查", b.checks.Load())
	}
}

// TestAutomaticCheckRepeatsWhileLatest 验证没有新版本时后台任务按周期继续发现。
func TestAutomaticCheckRepeatsWhileLatest(t *testing.T) {
	b := &automaticBackend{}
	m := New("1.0.0", b)
	defer m.Close()
	m.startAutomatic(time.Millisecond, 2*time.Millisecond)
	waitChecks(t, b, 2)
	if state := m.Status(); state.Phase != "latest" || state.Error != "" {
		t.Fatal(state)
	}
	if b.downloads.Load() != 0 || b.restarts.Load() != 0 {
		t.Fatal("后台周期检查触发下载或重启")
	}
}

// sourceTestBackend 将真实 githubReleaseSource 接入 Manager 状态机（测试二进制非打包 App，绕过 mygo.Updater.Enabled 限制）。
type sourceTestBackend struct {
	source      *githubReleaseSource
	current     string
	prereleases bool
	release     *Release
}

func (b *sourceTestBackend) Enabled() bool { return true }

func (b *sourceTestBackend) Check(ctx context.Context) (*Release, error) {
	body, err := b.source.Manifest(ctx, b.prereleases)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	var manifest manifestFile
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	target, targetOK := parseSemanticVersion(releaseTagPrefix + manifest.Version)
	cur, _ := parseSemanticVersion(releaseTagPrefix + b.current)
	if manifest.Version == "" || manifest.Version == "0.0.0" || !targetOK || compareSemanticVersion(target, cur) <= 0 {
		b.release = nil
		return nil, nil
	}
	notes := b.source.aggregateNotes(ctx, b.current, manifest.Version, manifest.Notes, b.prereleases)
	b.release = &Release{Version: manifest.Version, Notes: notes}
	return b.release, nil
}

func (b *sourceTestBackend) Download(context.Context, func(int64, int64)) error { return nil }
func (b *sourceTestBackend) Restart() error                                     { return nil }

// TestEndToEndCrossVersionLatestDiscovery 验证真实源与状态机组合：V0 先看到 V1，线上随后发布 V2 且顺序错乱，复查后直接给出 V2 及 V2+V1 说明。
func TestEndToEndCrossVersionLatestDiscovery(t *testing.T) {
	published := []string{"v0.1.0"}
	notes := map[string]string{"v0.1.0": "V1 变更", "v0.2.0": "V2 变更", "v0.3.0": "V3 变更"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/"+githubRepository+"/releases":
			// 模拟页面乱序展示，版本最高的不放在第一条。
			sections := make([]string, 0, len(published))
			for i := len(published) - 1; i >= 0; i-- {
				sections = append(sections, releaseSectionFor(published[i], true))
			}
			// 首条放中间版本，制造“不是第一条就最高”的场景。
			if len(published) >= 2 {
				sections[0], sections[len(sections)/2] = sections[len(sections)/2], sections[0]
			}
			_, _ = io.WriteString(w, releasesPageFor(0, sections...))
		default:
			if strings.HasSuffix(r.URL.Path, "/update-darwin-arm64.json") {
				tag := strings.Split(strings.TrimPrefix(r.URL.Path, "/"+githubRepository+"/releases/download/"), "/")[0]
				_, _ = io.WriteString(w, fmt.Sprintf(`{"version":%q,"notes":%q,"url":"a","signature":"s"}`, strings.TrimPrefix(tag, releaseTagPrefix), notes[tag]))
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	src := newGitHubReleaseSourceFor(server.Client(), server.URL, githubRepository, "darwin-arm64")
	backend := &sourceTestBackend{source: src, current: "0.0.9", prereleases: true}
	m := New("0.0.9", backend)
	defer m.Close()

	if s := m.Check(); s.Phase != "available" || s.Version != "0.1.0" {
		t.Fatalf("首次应只发现 V1: %+v", s)
	}
	// 线上连发 V2 和 V3，且 15 秒候选缓存尚未过期也能通过过期时间后或清理缓存发现；模拟 15 分钟周期到时缓存自然过期。
	published = append(published, "v0.3.0", "v0.2.0")
	src.mu.Lock()
	src.candidatesAt = time.Now().Add(-time.Minute)
	src.mu.Unlock()

	state := m.check(false)
	if state.Phase != "available" || state.Version != "0.3.0" {
		t.Fatalf("线上更新到 V3 后未直接提示最高版本: %+v", state)
	}
	for _, want := range []string{"0.3.0\nV3 变更", "0.2.0\nV2 变更", "0.1.0\nV1 变更"} {
		if !strings.Contains(state.Notes, want) {
			t.Fatalf("跨版本更新说明缺少 %q:\n%s", want, state.Notes)
		}
	}
}
