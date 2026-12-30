package updates

import (
	"context"
	"errors"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
)

// desktopBackend 持有 MyGo 检查结果与更新源，前端不能自行指定 URL、版本或跳过签名。
type desktopBackend struct {
	// release 是最近一次成功检查得到的待安装版本；下载开始前由 Manager 串行保证不变。
	release *mygo.Update
	// source 是固定的公开 Releases 更新源，用于汇总当前版本到目标版本之间的发行说明。
	source *githubReleaseSource
	// prereleases 表示当前构建是否属于测试版渠道（跟随测试版与正式版）。
	prereleases bool
}

// NewDesktop 接入 MyGo 更新器并通过公开 Releases 分页发现最高版本；测试版跟随后续测试版和正式版，正式版只检查正式发布。
func NewDesktop(version string) *Manager {
	prereleases := strings.Contains(version, "-")
	// 统一 MyGo 内部版本比较基准与界面当前版本，避免部分平台包元数据缺省或格式差异影响判断。
	mygo.App.SetVersion(version)
	mygo.Updater.SetPrereleases(prereleases)
	source := newGitHubReleaseSource()
	mygo.Updater.SetSource(source)
	return New(version, &desktopBackend{source: source, prereleases: prereleases})
}

// Enabled 按 MyGo 的构建信息和安装位置判断能否安全自更新。
func (b *desktopBackend) Enabled() bool { return mygo.Updater.Enabled() }

// Check 由官方更新源读取最高版本清单，MyGo 按语义版本拒绝降级；跨版本时汇总中间版本说明。
func (b *desktopBackend) Check(ctx context.Context) (*Release, error) {
	release, err := mygo.Updater.Check(ctx)
	if err != nil {
		return nil, err
	}
	if release == nil {
		// 复查暂未看到更新时保留最近一次有效目标句柄；仅当 Manager 仍处 available 时才可能下载该目标，
		// 与 Manager 在源短暂不可见时保留可用版本的行为保持一致。
		return nil, nil
	}
	b.release = release
	notes := release.Notes
	if b.source != nil {
		current := mygo.App.Version()
		notes = b.source.aggregateNotes(ctx, current, release.Version, release.Notes, b.prereleases)
	}
	return &Release{Version: release.Version, Notes: notes}, nil
}

// Download 复用 MyGo 的下载、签名校验、暂存与退出后替换，不直接写业务数据。
func (b *desktopBackend) Download(ctx context.Context, progress func(int64, int64)) error {
	release := b.release
	if release == nil {
		return errors.New("没有已检查的更新")
	}
	return release.Install(ctx, progress)
}

// Restart 正常退出并在安装完成后打开新版。
func (b *desktopBackend) Restart() error {
	if runtime.GOOS == "darwin" {
		if err := scheduleMacUpdateRelaunch(); err != nil {
			return err
		}
		mygo.App.Quit()
		return nil
	}
	mygo.App.Relaunch()
	return nil
}
