// Package settings 维护不依赖桌面宿主的全局设置：默认值、校验与 SQLite 持久化。
package settings

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"time"
)

// maxRefreshMinutes 是 time.Duration 可完整表示的最大整数分钟数，避免定时任务转换后溢出。
const maxRefreshMinutes = int64(math.MaxInt64) / int64(time.Minute)

// GeneralSettings 是常规设置：外观、窗口行为、页面刷新和模型目录自动更新。
type GeneralSettings struct {
	// Appearance 界面外观：light 浅色、dark 深色、system 跟随系统。
	Appearance string `json:"appearance"`
	// CloseAction 关闭主窗口后的行为：background 继续运行，quit 退出应用。
	CloseAction string `json:"closeAction"`
	// BackgroundEntry 后台运行时保留的系统入口：menu、dock 或 both。
	BackgroundEntry string `json:"backgroundEntry"`
	// DashboardSeconds 总览刷新间隔，单位秒。
	DashboardSeconds int `json:"dashboardSeconds"`
	// ModelAutoUpdate 是否后台更新模型目录及未修改的来源价格，默认开启。
	ModelAutoUpdate bool `json:"modelAutoUpdate"`
	// ModelUpdateHours 自动检查间隔，单位小时，范围 1～8760；关闭时仍保留。
	ModelUpdateHours int `json:"modelUpdateHours"`
}

// UnmarshalJSON 兼容旧版分钟配置，向上取整到小时以免升级后检查更频繁。
func (g *GeneralSettings) UnmarshalJSON(data []byte) error {
	type generalSettings GeneralSettings
	value := struct {
		*generalSettings
		Hours         *int `json:"modelUpdateHours"`
		LegacyMinutes *int `json:"modelUpdateMinutes"`
	}{generalSettings: (*generalSettings)(g)}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.Hours != nil {
		g.ModelUpdateHours = *value.Hours
	} else if value.LegacyMinutes != nil {
		minutes := *value.LegacyMinutes
		if minutes < 1 || minutes > 525600 {
			return errors.New("旧版模型更新间隔须为 1～525600 分钟的整数")
		}
		g.ModelUpdateHours = (minutes + 59) / 60
	}
	return nil
}

// GatewaySettings 是本机网关的监听设置；监听地址固定为 127.0.0.1。
type GatewaySettings struct {
	// Port 监听的 TCP 端口，范围 1024～65535。
	Port int `json:"port"`
}

// AccountRefresh 分别控制余额、Key 信息定时查询，以及启动和窗口恢复查询。
type AccountRefresh struct {
	// Enabled 是否定时刷新余额，沿用旧字段，默认关闭。
	Enabled bool `json:"enabled"`
	// Minutes 余额刷新间隔，单位分钟，范围 1～153722867。
	Minutes int `json:"minutes"`
	// KeyEnabled 是否定时刷新上游 Key 信息，默认关闭。
	KeyEnabled bool `json:"keyEnabled"`
	// KeyMinutes Key 信息刷新间隔，单位分钟，范围 1～153722867。
	KeyMinutes int `json:"keyMinutes"`
	// OnVisible 是否在启动及隐藏/最小化恢复后刷新，默认关闭。
	OnVisible bool `json:"onVisible"`
}

// AttentionSettings 是总览提醒的展示偏好，只控制展示，不启动采集或验证任务。
type AttentionSettings struct {
	// SystemNotifications 仅向本机通知中心发送新关注事项，旧设置默认关闭。
	SystemNotifications bool `json:"systemNotifications"`
	// Balance 是否展示供应商余额不足。
	Balance bool `json:"balance"`
	// Difference 是否展示模型验证差异。
	Difference bool `json:"difference"`
	// Health 是否展示供应商健康异常。
	Health bool `json:"health"`
	// Rate 是否展示 Key 倍率变化。
	Rate bool `json:"rate"`
	// BalanceThreshold 余额低于该美元金额时提醒，零是有效阈值。
	BalanceThreshold float64 `json:"balanceThreshold"`
}

// DefaultGeneral 返回常规设置默认值：浅色、关闭窗口继续运行、仅保留菜单栏入口。
func DefaultGeneral() GeneralSettings {
	return GeneralSettings{Appearance: "light", CloseAction: "background", BackgroundEntry: "menu", DashboardSeconds: 10, ModelAutoUpdate: true, ModelUpdateHours: 1}
}

// DefaultGateway 返回默认监听端口。
func DefaultGateway() GatewaySettings { return GatewaySettings{Port: 18080} }

// DefaultAccountRefresh 返回三个开关均关闭、余额 5 分钟与 Key 信息 30 分钟的默认设置。
func DefaultAccountRefresh() AccountRefresh { return AccountRefresh{Minutes: 5, KeyMinutes: 30} }

// DefaultAttention 返回四项提醒全部开启、余额阈值 10 美元的默认偏好。
func DefaultAttention() AttentionSettings {
	return AttentionSettings{Balance: true, Difference: true, Health: true, Rate: true, BalanceThreshold: 10}
}

// Validate 只接受界面提供的取值，拒绝后保留原设置。
func (g GeneralSettings) Validate() error {
	if g.Appearance != "light" && g.Appearance != "dark" && g.Appearance != "system" {
		return errors.New("外观只能是浅色、深色或跟随系统")
	}
	if g.CloseAction != "background" && g.CloseAction != "quit" {
		return errors.New("请选择关闭窗口后继续运行或退出应用")
	}
	if g.BackgroundEntry != "menu" && g.BackgroundEntry != "dock" && g.BackgroundEntry != "both" {
		return errors.New("请选择后台运行时显示的入口")
	}
	if g.DashboardSeconds != 10 && g.DashboardSeconds != 30 && g.DashboardSeconds != 60 {
		return errors.New("总览刷新间隔只能是 10、30 或 60 秒")
	}
	if g.ModelUpdateHours < 1 || g.ModelUpdateHours > 8760 {
		return errors.New("模型更新间隔须为 1～8760 小时的整数")
	}
	return nil
}

// Validate 限制端口在非特权范围内。
func (g GatewaySettings) Validate() error {
	if g.Port < 1024 || g.Port > 65535 {
		return errors.New("请输入 1024–65535 之间的整数端口")
	}
	return nil
}

// Validate 要求间隔为可转换为 time.Duration 的正整数分钟数；关闭时仍校验并保留间隔。
func (a AccountRefresh) Validate() error {
	if a.Minutes < 1 || a.KeyMinutes < 1 || int64(a.Minutes) > maxRefreshMinutes || int64(a.KeyMinutes) > maxRefreshMinutes {
		return errors.New("请输入 1～153722867 分钟之间的整数刷新间隔")
	}
	return nil
}

// Validate 拒绝负数与非有限阈值。
func (a AttentionSettings) Validate() error {
	if math.IsNaN(a.BalanceThreshold) || math.IsInf(a.BalanceThreshold, 0) || a.BalanceThreshold < 0 {
		return errors.New("请填写不小于 0 的余额阈值")
	}
	return nil
}

// accessKeyPattern 限定访问密钥为 1～256 个可见 ASCII 字符。
var accessKeyPattern = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)

// ValidateAccessKey 校验网关访问密钥的字符与长度；密钥本身由系统凭据存储保存。
func ValidateAccessKey(value string) error {
	if !accessKeyPattern.MatchString(value) {
		return errors.New("密钥须为 1–256 个英文字符、数字或符号，不能包含空格")
	}
	return nil
}
