package app

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/CodeZen-Lizhi/vela/internal/models"
	"github.com/CodeZen-Lizhi/vela/internal/settings"
)

// TestAttentionDelivery 验证拒绝权限不覆盖旧设置，开启后只测试一次，关闭后忽略在途事件。
func TestAttentionDelivery(t *testing.T) {
	store, err := models.Open(filepath.Join(t.TempDir(), "vela.sqlite"), http.DefaultClient, "https://example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	prefs, err := settings.New(store.DB())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	denied := errors.New("拒绝授权")
	service := NewVelaService(Options{Settings: prefs, NotifyAttention: func(context.Context, string, string) error {
		calls++
		if calls == 1 {
			return denied
		}
		return nil
	}})
	ctx := t.Context()
	value := settings.DefaultAttention()
	value.SystemNotifications = true
	if err := service.SaveAttentionSettings(ctx, value); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if got, err := prefs.Attention(ctx); err != nil || got.SystemNotifications {
		t.Fatalf("拒绝后设置异常：%+v %v", got, err)
	}
	for _, enabled := range []bool{true, true, false} {
		value.SystemNotifications = enabled
		if err := service.SaveAttentionSettings(ctx, value); err != nil {
			t.Fatal(err)
		}
		if err := service.NotifyAttention(ctx, "倍率降低", "示例"); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 4 {
		t.Fatalf("预期两次测试和两次提醒，实际 %d", calls)
	}
}
