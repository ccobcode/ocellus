package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Telegram 接收配置的键。
const (
	telegramChat  = "chat_id"
	telegramTopic = "topic_id"
)

const (
	telegramAPI = "https://api.telegram.org"
	// telegramLimit 低于 Bot API 的 4096，为标题与正文间的换行留余量。
	telegramLimit   = 4000
	telegramTimeout = 20 * time.Second
)

var (
	telegramTokenRe = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{20,}$`)
	telegramChatRe  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,31})$`)
	telegramTopicRe = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
)

// telegram 经 Bot API 的 sendMessage 发送；出网代理取进程环境的 HTTPS_PROXY。
type telegram struct {
	base   string
	client *http.Client
}

func newTelegram() *telegram {
	return &telegram{base: telegramAPI, client: &http.Client{
		Timeout: telegramTimeout,
		// 令牌在 URL 路径里，不随重定向交给别的主机。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (*telegram) check(settings map[string]string, secret string) (map[string]string, error) {
	if !telegramTokenRe.MatchString(secret) {
		return nil, invalid(Error{Key: "notification.telegram.tokenInvalid", Msg: "the bot token is missing or malformed"})
	}
	chat, topic := settings[telegramChat], settings[telegramTopic]
	if !telegramChatRe.MatchString(chat) {
		return nil, invalid(Error{Key: "notification.telegram.chatInvalid", Msg: "the chat ID must be a number or an @username"})
	}
	out := map[string]string{telegramChat: chat}
	if topic != "" {
		if !telegramTopicRe.MatchString(topic) {
			return nil, invalid(Error{Key: "notification.telegram.topicInvalid", Msg: "the topic ID must be a positive number"})
		}
		out[telegramTopic] = topic
	}
	return out, nil
}

func (*telegram) limit() int { return telegramLimit }

type telegramRequest struct {
	ChatID      string `json:"chat_id"`
	TopicID     int64  `json:"message_thread_id,omitempty"`
	Text        string `json:"text"`
	ParseMode   string `json:"parse_mode"`
	LinkPreview struct {
		Disabled bool `json:"is_disabled"`
	} `json:"link_preview_options"`
}

type telegramAnswer struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
	Parameters  struct {
		MigrateToChatID int64 `json:"migrate_to_chat_id"`
		RetryAfter      int   `json:"retry_after"`
	} `json:"parameters"`
}

func (t *telegram) send(ctx context.Context, settings map[string]string, secret string, m Message) error {
	head := strings.IndexByte(m.Title, '\n') + 1 // 页眉不加粗；没有页眉时为 0
	req := telegramRequest{ChatID: settings[telegramChat], ParseMode: "HTML",
		Text: html.EscapeString(m.Title[:head]) + "<b>" + html.EscapeString(m.Title[head:]) + "</b>"}
	if m.Body != "" {
		req.Text += "\n" + html.EscapeString(m.Body)
	}
	req.TopicID, _ = strconv.ParseInt(settings[telegramTopic], 10, 64)
	// 正文含目标地址：关闭链接预览，避免 Telegram 的服务器去抓取目标。
	req.LinkPreview.Disabled = true
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+secret+"/sendMessage", bytes.NewReader(raw))
	if err != nil {
		return &sendError{msg: "build the Telegram request failed", permanent: true}
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := t.client.Do(r)
	if err != nil {
		// url.Error 的文本带有含令牌的请求地址，只留底层原因。
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return &sendError{msg: "Telegram is unreachable: " + err.Error()}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return &sendError{msg: "read the Telegram answer: " + err.Error()}
	}
	var answer telegramAnswer
	if json.Unmarshal(body, &answer) != nil {
		return &sendError{msg: fmt.Sprintf("Telegram answered HTTP %d", res.StatusCode)}
	}
	if answer.OK {
		return nil
	}
	out := &sendError{msg: strings.TrimSpace(answer.Description), retryAfter: time.Duration(answer.Parameters.RetryAfter) * time.Second}
	if out.msg == "" {
		out.msg = fmt.Sprintf("Telegram answered HTTP %d", res.StatusCode)
	}
	if id := answer.Parameters.MigrateToChatID; id != 0 {
		out.msg += fmt.Sprintf(" (new chat ID: %d)", id)
	}
	out.permanent = res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests
	return out
}
