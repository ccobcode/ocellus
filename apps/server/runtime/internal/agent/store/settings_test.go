package store

import (
	"context"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
)

// 运行设置与个人偏好各只有一行: 设置第一次读时写入缺省值, 再读与保存都落在这一行上; 偏好只改给了的列.
func TestSettingsAndPreferencesKeepOneRow(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	for range 2 {
		if raw, err := st.Settings(ctx, []byte(`{"a":1}`)); err != nil || string(raw) != `{"a":1}` {
			t.Fatalf("settings start from the default: %s %v", raw, err)
		}
	}
	if err := st.SaveSettings(ctx, []byte(`{"b":2}`)); err != nil {
		t.Fatal(err)
	}
	if raw, err := st.Settings(ctx, []byte(`{"a":1}`)); err != nil || string(raw) != `{"b":2}` {
		t.Fatalf("saved settings replace the default: %s %v", raw, err)
	}

	model, effort := "m", "high"
	for _, p := range []config.ChoicePatch{{Model: &model}, {Effort: &effort}} {
		if err := st.RememberChoice(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetReplyLanguage(ctx, "zh-CN"); err != nil {
		t.Fatal(err)
	}
	if p, err := st.Preferences(ctx); err != nil || p.ReplyLanguage != "zh-CN" || p.Model != "m" || p.Effort != "high" || p.Thinking != "" {
		t.Fatalf("each save changes only its own columns: %+v %v", p, err)
	}
}
