package updates

import (
	"context"
	"errors"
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
	m.Check()
	if b.restarts.Load() != 0 || b.checks.Load() != 1 {
		t.Fatal("完成前自动重启或检查覆盖")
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

// TestAutomaticCheckDiscoversUpdateWithoutDownload 验证后台只发现版本，不下载或重启。
func TestAutomaticCheckDiscoversUpdateWithoutDownload(t *testing.T) {
	b := &automaticBackend{release: &Release{Version: "2.0.0", Notes: "notes"}}
	m := New("1.0.0", b)
	defer m.Close()
	m.startAutomatic(time.Millisecond, 2*time.Millisecond)
	state := waitPhase(t, m, "available")
	if state.LastCheckedAt <= 0 || state.Version != "2.0.0" || state.Notes != "notes" {
		t.Fatal(state)
	}
	time.Sleep(20 * time.Millisecond)
	if b.checks.Load() != 1 || b.downloads.Load() != 0 || b.restarts.Load() != 0 {
		t.Fatalf("后台发现越过边界: checks=%d downloads=%d restarts=%d", b.checks.Load(), b.downloads.Load(), b.restarts.Load())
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
