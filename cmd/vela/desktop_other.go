//go:build !darwin

package main

import (
	_ "embed"

	"github.com/egoist/mygo"
)

// trayIconPNG 使用 Vela 的彩色应用图标。
//
//go:embed assets/tray-windows.png
var trayIconPNG []byte

// configureWindow 由宿主按平台放置原生窗口按钮。
func configureWindow(_ *mygo.WindowOptions) {}

// wantsTray 在继续运行网关时始终保留系统托盘入口。
func wantsTray() bool { return true }

// canHideToBackground 确保托盘注册失败时主窗口仍可访问。
func canHideToBackground() bool { return appTray != nil }

// showApplicationEntry 由原生窗口显示同步任务栏入口。
func showApplicationEntry() {}

// hideApplicationEntry 隐藏窗口时系统随之移除任务栏按钮。
func hideApplicationEntry() {}

// trayOptions 以彩色图标在系统托盘标识 Vela。
func trayOptions() mygo.TrayOptions {
	return mygo.TrayOptions{ID: "vela.status", Icon: trayIconPNG, ToolTip: "Vela AI Gateway"}
}
