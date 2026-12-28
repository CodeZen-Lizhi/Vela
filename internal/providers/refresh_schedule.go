package providers

import (
	"context"
	"time"

	"github.com/CodeZen-Lizhi/vela/internal/settings"
)

// silentRefreshKey 将后台查询的失败反馈与主动查询隔离，只在当前批次上下文生效。
type silentRefreshKey struct{}

// isSilentRefresh 区分共享任务中用户主动请求的余额或指定 Key，其他后台范围保持静默。
func isSilentRefresh(ctx context.Context, keyID ...string) bool {
	silent, _ := ctx.Value(silentRefreshKey{}).(func(string) bool)
	if silent == nil {
		return false
	}
	if len(keyID) == 0 {
		return silent("")
	}
	return silent(keyID[0])
}

// RefreshBackground 静默查询所选范围，单项失败不阻断其他对象，失败不更新前台可见状态。
func (a *Accounts) RefreshBackground(ctx context.Context, balance, keys bool) error {
	a.syncNow(ctx, "", balance, keys, false)
	return ctx.Err()
}

// Run 分别按余额和 Key 的分钟周期查询；设置每秒重读，查询失败不停止后续周期。
func (a *Accounts) Run(ctx context.Context, readSettings func(context.Context) (settings.AccountRefresh, error)) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	return a.run(ctx, readSettings, ticker.C)
}

// run 使用独立到期时间，修改一组间隔不会重置另一组；同拍到期合为一次批次但范围保持独立。
func (a *Accounts) run(ctx context.Context, readSettings func(context.Context) (settings.AccountRefresh, error), ticks <-chan time.Time) error {
	var balanceNext, keyNext time.Time
	var previous settings.AccountRefresh
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now, ok := <-ticks:
			if !ok {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			config, err := readSettings(ctx)
			if err != nil || config.Validate() != nil {
				continue
			}
			balance := scheduleDue(now, config.Enabled, config.Minutes, previous.Minutes, &balanceNext)
			keys := scheduleDue(now, config.KeyEnabled, config.KeyMinutes, previous.KeyMinutes, &keyNext)
			previous = config
			if balance || keys {
				_ = a.RefreshBackground(ctx, balance, keys)
			}
		}
	}
}

// scheduleDue 关闭时清空期限，开启或间隔改变后从当前拍开始计算完整周期。
func scheduleDue(now time.Time, enabled bool, minutes, previous int, next *time.Time) bool {
	if !enabled {
		*next = time.Time{}
		return false
	}
	if next.IsZero() || minutes != previous {
		*next = now.Add(time.Duration(minutes) * time.Minute)
	}
	if now.Before(*next) {
		return false
	}
	*next = now.Add(time.Duration(minutes) * time.Minute)
	return true
}
