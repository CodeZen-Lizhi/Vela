package main

import (
	_ "embed"

	"github.com/egoist/mygo"
)

// trayIconPNG 由 macOS 根据菜单栏外观绘制。
//
//go:embed assets/tray.png
var trayIconPNG []byte

// configureWindow 为左上角的原生窗口按钮保留位置。
func configureWindow(options *mygo.WindowOptions) {
	options.TrafficLightPosition = &mygo.Point{X: 8, Y: 8}
}

// wantsTray 根据已保存偏好决定是否显示菜单栏图标。
func wantsTray() bool { return general.BackgroundEntry != "dock" }

// canHideToBackground 允许通过 Dock 或菜单栏重新打开窗口。
func canHideToBackground() bool { return true }

// showApplicationEntry 在主窗口打开时恢复 Dock 图标。
func showApplicationEntry() { mygo.App.Dock.Show() }

// hideApplicationEntry 仅在菜单栏入口可用且用户选择它时隐藏 Dock。
func hideApplicationEntry() {
	if general.BackgroundEntry == "menu" && appTray != nil {
		mygo.App.Dock.Hide()
	}
}

// trayOptions 使用 macOS 自带的模板图标着色。
func trayOptions() mygo.TrayOptions {
	return mygo.TrayOptions{ID: "vela.status", Icon: trayIconPNG, IconIsTemplate: true, ToolTip: "Vela AI Gateway"}
}
