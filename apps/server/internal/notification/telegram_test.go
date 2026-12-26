package notification

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const botToken = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestTelegramSettings(t *testing.T) {
	tg := newTelegram()
	for _, c := range []struct {
		chat, topic, token, key string
	}{
		{"-1001234567890", "", botToken, ""},
		{"@security_team", "42", botToken, ""},
		{"security team", "", botToken, "notification.telegram.chatInvalid"},
		{"", "", botToken, "notification.telegram.chatInvalid"},
		{"1", "0", botToken, "notification.telegram.topicInvalid"},
		{"1", "", "", "notification.telegram.tokenInvalid"},
		{"1", "", "123456:AAA/../../x", "notification.telegram.tokenInvalid"},
	} {
		out, err := tg.check(map[string]string{"chat_id": c.chat, "topic_id": c.topic, "other": "x"}, c.token)
		if errorKey(err) != c.key {
			t.Errorf("%+v: %v", c, err)
		}
		if err == nil && (out["chat_id"] != c.chat || out["topic_id"] != c.topic || out["other"] != "") {
			t.Errorf("%+v: settings %v", c, out)
		}
	}
}

// 消息以 HTML 发出且转义，只有标题加粗、页眉不加粗，关闭链接预览（正文含目标地址）。
func TestTelegramSendsOneMessage(t *testing.T) {
	var path string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer srv.Close()
	tg := newTelegram()
	tg.base = srv.URL
	settings := map[string]string{"chat_id": "-100", "topic_id": "7"}
	if err := tg.send(context.Background(), settings, botToken, Message{Title: "🔴 [High] · Ocellus\nXSS <script>", Body: "a & b"}); err != nil {
		t.Fatal(err)
	}
	if path != "/bot"+botToken+"/sendMessage" {
		t.Errorf("path %s", path)
	}
	preview, _ := body["link_preview_options"].(map[string]any)
	if body["chat_id"] != "-100" || body["message_thread_id"] != float64(7) || body["parse_mode"] != "HTML" ||
		body["text"] != "🔴 [High] · Ocellus\n<b>XSS &lt;script&gt;</b>\na &amp; b" || preview["is_disabled"] != true {
		t.Errorf("body %v", body)
	}
}

func TestTelegramFailures(t *testing.T) {
	var status int
	var answer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	tg := newTelegram()
	tg.base = srv.URL
	send := func() *sendError {
		t.Helper()
		e, ok := errors.AsType[*sendError](tg.send(context.Background(), map[string]string{"chat_id": "1"}, botToken, Message{Title: "t"}))
		if !ok {
			t.Fatal("want a sendError")
		}
		if strings.Contains(e.msg, botToken) {
			t.Fatalf("the error leaks the token: %s", e.msg)
		}
		return e
	}
	for _, c := range []struct {
		status int
		answer string
		want   sendError
	}{
		{400, `{"ok":false,"description":"Bad Request: chat not found"}`, sendError{msg: "Bad Request: chat not found", permanent: true}},
		{400, `{"ok":false,"description":"Bad Request: upgraded","parameters":{"migrate_to_chat_id":-1009}}`,
			sendError{msg: "Bad Request: upgraded (new chat ID: -1009)", permanent: true}},
		{429, `{"ok":false,"description":"Too Many Requests","parameters":{"retry_after":5}}`, sendError{msg: "Too Many Requests", retryAfter: 5 * time.Second}},
		{502, `<html>`, sendError{msg: "Telegram answered HTTP 502"}},
	} {
		status, answer = c.status, c.answer
		if got := send(); *got != c.want {
			t.Errorf("%d %s: %+v", c.status, c.answer, *got)
		}
	}
	srv.Close()
	if got := send(); got.permanent || !strings.HasPrefix(got.msg, "Telegram is unreachable: ") {
		t.Errorf("unreachable: %+v", *got)
	}
}
