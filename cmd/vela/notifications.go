package main

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/egoist/mygo"
)

// attentionClicked 让已打开的窗口切回总览，冷启动默认显示总览。
var attentionClicked = mygo.NewEvent[bool]("attention:clicked")

// showAttentionNotification 交给系统绘制横幅，适配系统外观和专注模式。
func showAttentionNotification(ctx context.Context, title, body string) error {
	if !mygo.NotificationsSupported() {
		return errors.New("当前环境不支持系统通知，请使用已安装的 Vela 应用")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	err := mygo.NewNotification(mygo.NotificationOptions{
		ID: "attention-" + rand.Text(), Title: title, Body: body,
	}).ShowContext(ctx)
	if errors.Is(err, mygo.ErrNotificationsDenied) {
		return errors.New("请在系统设置的「通知」中允许 Vela 发送通知，再重试")
	}
	return err
}
