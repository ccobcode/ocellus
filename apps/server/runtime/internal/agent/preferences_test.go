package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
)

// 控制台报来的界面语言记进偏好, 交给 Harness 写进上下文, 重启后读回; 只认 en 与 zh-CN, 别的 400 且不改.
// 运行设置的读数里没有偏好.
func TestTheReplyLanguageIsAPreference(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	req := moduleRequester(t, m)
	prefs := func(raw json.RawMessage) config.Preferences {
		t.Helper()
		var p config.Preferences
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return p
	}

	if code, data := req("PUT", "/preferences/reply-language", map[string]any{"reply_language": "zh-CN"}); code != 200 || string(data) != `{"reply_language":"zh-CN"}` {
		t.Fatalf("报语言: %d %s", code, data)
	}
	for _, body := range []any{map[string]any{"reply_language": "fr"}, map[string]any{"reply_language": ""}, map[string]any{}} {
		if code, _ := req("PUT", "/preferences/reply-language", body); code != 400 {
			t.Errorf("%v: %d", body, code)
		}
	}
	if code, data := req("GET", "/preferences", nil); code != 200 || prefs(data) != (config.Preferences{ReplyLanguage: "zh-CN"}) {
		t.Fatalf("拒绝的不改: %d %s", code, data)
	}
	if lang := m.replyLanguage; lang != "zh-CN" {
		t.Fatalf("交给 Harness 的回复语言: %q", lang)
	}
	var settings map[string]map[string]any
	if code, data := req("GET", "/settings", nil); code != 200 || json.Unmarshal(data, &settings) != nil {
		t.Fatalf("读运行设置: %d %s", code, data)
	}
	for _, key := range []string{"language", "chosen"} {
		if _, found := settings["settings"][key]; found {
			t.Errorf("运行设置里不该有 %s", key)
		}
	}

	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, t.TempDir(), nil)
	defer m2.Close(ctx)
	if lang := m2.replyLanguage; lang != "zh-CN" {
		t.Fatalf("重启后读回: %q", lang)
	}
}
