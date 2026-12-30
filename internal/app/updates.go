package app

import (
	"errors"

	"github.com/CodeZen-Lizhi/vela/internal/updates"
)

// ApplicationUpdate 返回更新状态，生成绑定和浏览器预览不会启动更新器。
func (s *VelaService) ApplicationUpdate() updates.Status {
	if s.updates == nil {
		return updates.Status{CurrentVersion: s.version, Phase: "idle"}
	}
	return s.updates.Status()
}

// CheckApplicationUpdate 检查固定官方源的最高可用版本，不接受前端提供下载地址。
func (s *VelaService) CheckApplicationUpdate() updates.Status {
	if s.updates == nil {
		return s.ApplicationUpdate()
	}
	return s.updates.Check()
}

// CheckStaleApplicationUpdate 在窗口恢复可见等时机按节流间隔触发后台复查，不下载、不重启。
func (s *VelaService) CheckStaleApplicationUpdate() updates.Status {
	if s.updates == nil {
		return s.ApplicationUpdate()
	}
	return s.updates.CheckIfStale()
}

// DownloadApplicationUpdate 下载并验证已检查的最新版本，下载完成后等待用户确认重启。
func (s *VelaService) DownloadApplicationUpdate() error {
	if s.updates == nil {
		return errors.New("当前环境不支持应用更新")
	}
	return s.updates.Download()
}

// RestartApplicationUpdate 仅允许已校验完成且仍为最新目标的更新进入正常重启链路。
func (s *VelaService) RestartApplicationUpdate() error {
	if s.updates == nil {
		return errors.New("当前环境不支持应用更新")
	}
	return s.updates.Restart()
}
