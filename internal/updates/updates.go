// Package updates 管理应用更新的后台发现与用户确认后的下载校验和替换。
package updates

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	// automaticInitialDelay 给应用启动留出窗口初始化时间，再执行首次后台检查。
	automaticInitialDelay = 5 * time.Second
	// automaticInterval 控制应用持续运行时的后台发现频率；不会触发下载或重启。
	automaticInterval = 15 * time.Minute
	// checkTimeout 控制单次远端发现与跨版本说明读取的总超时，避免网络阻塞拖垮状态机。
	checkTimeout = 45 * time.Second
	// visibleRecheckInterval 限制窗口重新可见时的后台复查频率，避免频繁切窗重复请求更新源。
	visibleRecheckInterval = 5 * time.Minute
)

// Status 是界面可读取的更新状态；下载失败保留已检查的新版本，允许重试。
type Status struct {
	// Enabled 表示当前安装位置和构建支持自动更新。
	Enabled bool `json:"enabled"`
	// CurrentVersion 是正在运行的版本，Version 是已检查到的新版本。
	CurrentVersion string `json:"currentVersion"`
	Version        string `json:"version"`
	// LastCheckedAt 是本次运行最近一次成功检查的 Unix 毫秒时间，零表示尚未成功。
	LastCheckedAt int64 `json:"lastCheckedAt"`
	// Notes 是纯文本显示的发行说明（跨版本时含中间版本），不作为 HTML 执行。
	Notes string `json:"notes"`
	// Phase 为 idle、checking、latest、available、downloading、ready 或 restarting。
	// 已有 available 或 ready 版本进行复查时保持原 Phase，避免界面可用操作闪烁。
	Phase string `json:"phase"`
	// Checking 表示当前是否有检查任务在途（含保留原 Phase 的复查）。
	Checking bool `json:"checking"`
	// Downloaded 和 Total 是更新器报告的字节数，Total 为零时进度未知。
	Downloaded int64 `json:"downloaded"`
	Total      int64 `json:"total"`
	// Error 保留本次失败原因，不能用“最新版本”冒充检查失败。
	Error string `json:"error"`
}

// Release 只携带已检查到的版本和说明；实际待下载目标由更新器持有。
type Release struct {
	// Version 和 Notes 来自更新清单。
	Version string
	Notes   string
}

// Backend 隔离系统更新器，所有安装目标、签名校验与进程替换均由它负责。
type Backend interface {
	// Enabled 判断当前构建和安装位置能否更新。
	Enabled() bool
	// Check 读取固定更新源并保存已检查目标，nil 表示没有更新。
	Check(context.Context) (*Release, error)
	// Download 下载已检查版本，回报字节进度并验证签名。
	Download(context.Context, func(int64, int64)) error
	// Restart 按正常退出链路重新启动已校验的版本，返回发起失败的原因。
	Restart() error
}

// Manager 串行管理检查和下载，关闭时取消并等待任务，不因切换设置分类中断下载。
type Manager struct {
	// mu 保护状态和 closed；work/cancel 管理所有异步任务的退出。
	mu      sync.Mutex
	state   Status
	backend Backend
	// checkDone 在当前检查结束时关闭；非 nil 即表示检查在途，手动检查与下载/重启据此协调。
	checkDone chan struct{}
	// lastCheckedTime 是最近一次成功检查的本地时间，用于窗口可见时的节流复查。
	lastCheckedTime time.Time
	// automatic 表示后台发现任务已启动，重复调用不会叠加定时任务。
	automatic bool
	ctx       context.Context
	cancel    context.CancelFunc
	work      sync.WaitGroup
	closed    bool
}

// New 创建更新管理器；后台发现由 StartAutomatic 开启，下载与重启仍需显式操作。
func New(version string, backend Backend) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{state: Status{CurrentVersion: version, Phase: "idle"}, backend: backend, ctx: ctx, cancel: cancel}
}

// statusLocked 返回已持有互斥锁时的状态快照，并刷新安装能力与在途检查标记。
func (m *Manager) statusLocked() Status {
	state := m.state
	state.Enabled = m.backend.Enabled()
	state.Checking = m.checkDone != nil
	return state
}

// Status 返回当前一致快照，并核对系统是否允许更新此安装位置。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

// StartAutomatic 安排启动后的首次检查和定期复查；只更新可用版本，不下载、安装或重启。
func (m *Manager) StartAutomatic() {
	m.startAutomatic(automaticInitialDelay, automaticInterval)
}

// startAutomatic 允许测试缩短等待时间；非正间隔按默认周期处理，避免忙循环。
func (m *Manager) startAutomatic(initial, interval time.Duration) {
	if initial < 0 {
		initial = 0
	}
	if interval <= 0 {
		interval = automaticInterval
	}
	m.mu.Lock()
	if m.closed || m.automatic || !m.backend.Enabled() {
		m.mu.Unlock()
		return
	}
	m.automatic = true
	m.work.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.work.Done()
		timer := time.NewTimer(initial)
		defer timer.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case <-timer.C:
			}
			m.check(false)
			timer.Reset(interval)
		}
	}()
}

// Check 手动检查最新版本；若已有检查在途则等待并复用同一次结果。
func (m *Manager) Check() Status {
	return m.check(true)
}

// CheckIfStale 在窗口重新可见等场景下按节流策略触发后台复查；正在下载、重启或距上次成功检查过近时不重复发起。
func (m *Manager) CheckIfStale() Status {
	m.mu.Lock()
	if m.closed || !m.backend.Enabled() || m.checkDone != nil || m.state.Phase == "downloading" || m.state.Phase == "restarting" {
		state := m.statusLocked()
		m.mu.Unlock()
		return state
	}
	if !m.lastCheckedTime.IsZero() && time.Since(m.lastCheckedTime) < visibleRecheckInterval {
		state := m.statusLocked()
		m.mu.Unlock()
		return state
	}
	m.mu.Unlock()
	return m.check(false)
}

// check 串行执行检查；已发现（available）和已下载待重启（ready）状态仍允许后台与手动复查，避免停留中间版本。
func (m *Manager) check(manual bool) (result Status) {
	m.mu.Lock()
	if m.closed {
		state := m.statusLocked()
		m.mu.Unlock()
		return state
	}
	if m.checkDone != nil {
		done := m.checkDone
		if !manual {
			state := m.statusLocked()
			m.mu.Unlock()
			return state
		}
		m.mu.Unlock()
		<-done
		return m.Status()
	}
	if m.state.Phase == "downloading" || m.state.Phase == "restarting" {
		state := m.statusLocked()
		m.mu.Unlock()
		return state
	}
	if !m.backend.Enabled() {
		if manual {
			m.state.Error = "当前为开发版、只读位置或安装目录不可写，请使用 DMG 安装到应用程序后再更新。"
		}
		state := m.statusLocked()
		m.mu.Unlock()
		return state
	}
	previous := m.state
	if previous.Phase != "available" && previous.Phase != "ready" {
		m.state.Phase = "checking"
	}
	m.state.Error = ""
	done := make(chan struct{})
	m.checkDone = done
	m.work.Add(1)
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(m.ctx, checkTimeout)
	release, err := m.backend.Check(ctx)
	cancel()

	m.mu.Lock()
	defer func() {
		m.checkDone = nil
		close(done)
		result = m.statusLocked()
		m.mu.Unlock()
		m.work.Done()
	}()
	if m.closed {
		return m.statusLocked()
	}
	if err != nil {
		// 失败时恢复检查前状态；手动检查额外展示错误原因，保留已发现或已下载版本与重试入口。
		m.state.Phase = previous.Phase
		m.state.Version = previous.Version
		m.state.Notes = previous.Notes
		m.state.Downloaded = previous.Downloaded
		m.state.Total = previous.Total
		if manual {
			m.state.Error = err.Error()
		} else {
			m.state.Error = previous.Error
		}
		return m.statusLocked()
	}
	now := time.Now()
	m.lastCheckedTime = now
	m.state.LastCheckedAt = now.UnixMilli()
	m.state.Error = ""
	if release == nil {
		// 已发现或已暂存的更新目标在远端暂时不可见时仍保留，避免丢失用户可安装的版本。
		if previous.Phase == "available" || previous.Phase == "ready" {
			m.state.Phase = previous.Phase
			m.state.Version = previous.Version
			m.state.Notes = previous.Notes
		} else {
			m.state.Phase = "latest"
			m.state.Version = ""
			m.state.Notes = ""
		}
		return m.statusLocked()
	}

	m.state.Version = release.Version
	m.state.Notes = release.Notes
	// 复查结果与已暂存包版本一致时保留 ready（无需重下）；出现更高版本时回到 available 重新下载最新包。
	if previous.Phase == "ready" && sameReleaseVersion(previous.Version, release.Version) {
		m.state.Phase = "ready"
	} else {
		m.state.Phase = "available"
		m.state.Downloaded = 0
		m.state.Total = 0
	}
	return m.statusLocked()
}

// waitForCheckLocked 等待在途检查结束（释放锁等待后再加锁），使下载或重启基于最新检查目标。
// 返回 false 表示管理器已关闭。
func (m *Manager) waitForCheckLocked() bool {
	for m.checkDone != nil && !m.closed {
		done := m.checkDone
		m.mu.Unlock()
		select {
		case <-done:
		case <-m.ctx.Done():
		}
		m.mu.Lock()
	}
	return !m.closed
}

// Download 启动已检查版本的下载；若后台复查在途则先等待其完成，确保下载最新目标。成功后仅进入 ready，须再次确认才重启。
func (m *Manager) Download() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.waitForCheckLocked() || m.state.Phase != "available" {
		return errors.New("请先检查可用更新，或等待当前下载完成")
	}
	m.state.Phase = "downloading"
	m.state.Error = ""
	m.state.Downloaded = 0
	m.state.Total = 0
	m.work.Add(1)
	go func() {
		defer m.work.Done()
		err := m.backend.Download(m.ctx, func(done, total int64) { m.mu.Lock(); m.state.Downloaded = done; m.state.Total = total; m.mu.Unlock() })
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed {
			return
		}
		if err != nil {
			m.state.Phase = "available"
			m.state.Error = err.Error()
		} else {
			m.state.Phase = "ready"
		}
	}()
	return nil
}

// Restart 仅在下载校验成功后触发一次正常重启；若复查刚发现更高版本则提示先下载最新版本。
func (m *Manager) Restart() error {
	m.mu.Lock()
	waited := m.checkDone != nil
	if !m.waitForCheckLocked() {
		m.mu.Unlock()
		return errors.New("更新尚未下载并校验完成")
	}
	if m.state.Phase != "ready" {
		m.mu.Unlock()
		if waited {
			return errors.New("发现更新版本，请先下载最新版本后再重启更新")
		}
		return errors.New("更新尚未下载并校验完成")
	}
	m.state.Phase = "restarting"
	m.mu.Unlock()
	if err := m.backend.Restart(); err != nil {
		m.mu.Lock()
		m.state.Phase = "ready"
		m.mu.Unlock()
		return err
	}
	return nil
}

// sameReleaseVersion 比较版本标识（忽略前导 v），判断已暂存包是否就是最新目标。
func sameReleaseVersion(a, b string) bool {
	return trimVersionPrefix(a) == trimVersionPrefix(b)
}

// trimVersionPrefix 去除版本号前可选的 v 前缀。
func trimVersionPrefix(v string) string {
	if len(v) > 0 && (v[0] == 'v' || v[0] == 'V') {
		return v[1:]
	}
	return v
}

// Close 拒绝新任务，取消在途下载并等待退出，之后桌面宿主才关闭其他资源。
func (m *Manager) Close() { m.mu.Lock(); m.closed = true; m.cancel(); m.mu.Unlock(); m.work.Wait() }
