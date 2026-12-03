package harness

import (
	"encoding/json"
	"encoding/xml"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/ctxml"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 模型上下文 XML 标签结构 (经 ctxml 编码): 同名标签沿用 Claude Code 结构, Ocellus 扩展标签统一带 ocellus- 前缀.

// systemReminder 表示 <system-reminder> 运行时提示 (可嵌套 <task-notification>).
type systemReminder struct {
	XMLName xml.Name          `xml:"system-reminder"`
	Text    string            `xml:",cdata"`
	Notice  *taskNotification `xml:"task-notification"`
}

// taskNotification 表示后台任务通知 (<task-notification>, 沿用 Claude Code 字段顺序; 构造见 notify.go).
type taskNotification struct {
	XMLName    xml.Name     `xml:"task-notification"`
	TaskID     string       `xml:"task-id"`
	ToolUseID  string       `xml:"tool-use-id,omitempty"`
	TaskType   string       `xml:"task-type"`
	OutputFile string       `xml:"output-file,omitempty"`
	Status     string       `xml:"status,omitempty"`
	Summary    ctxml.CDATA  `xml:"summary"`
	Result     *ctxml.CDATA `xml:"result"`
	Event      *ctxml.CDATA `xml:"event"`
}

func (n taskNotification) String() string {
	return ctxml.Marshal(systemReminder{Text: notificationLead, Notice: &n})
}

func optionalCDATA(s string) *ctxml.CDATA {
	if s == "" {
		return nil
	}
	return &ctxml.CDATA{Text: s}
}

type crossSessionMessage struct {
	XMLName xml.Name `xml:"cross-session-message"`
	From    int64    `xml:"from,attr"`
	Text    string   `xml:",cdata"`
}

// Skill 斜杠命令替换标签 (沿用 Claude Code).
type commandName struct {
	XMLName xml.Name `xml:"command-name"`
	Text    string   `xml:",chardata"`
}

type commandMessage struct {
	XMLName xml.Name `xml:"command-message"`
	Text    string   `xml:",chardata"`
}

type commandArgs struct {
	XMLName xml.Name `xml:"command-args"`
	Text    string   `xml:",cdata"`
}

type ocellusMention struct {
	XMLName xml.Name `xml:"ocellus-mention"`
	Kind    string   `xml:"kind,attr"`
	Key     string   `xml:"key,attr"`
	Label   string   `xml:"label,attr,omitempty"`
	Content string   `xml:",cdata"`
}

type ocellusAttachments struct {
	XMLName xml.Name `xml:"ocellus-attachments"`
	List    string   `xml:",cdata"`
}

type ocellusScheduledTask struct {
	XMLName xml.Name `xml:"ocellus-scheduled-task"`
	ID      string   `xml:"id,attr"`
	Text    string   `xml:",chardata"`
}

type ocellusLoopPrompt struct {
	XMLName xml.Name `xml:"ocellus-loop-prompt"`
	Prompt  string   `xml:",cdata"`
}

func textPart(v any) loop.Part {
	return loop.Part{Type: "text", Text: ctxml.Marshal(v)}
}

func reminderPart(text string) loop.Part {
	return textPart(systemReminder{Text: text})
}

const notificationLead = "[SYSTEM NOTIFICATION - NOT USER INPUT]\nThis is an automated background-task event, not a message from the user."

func peerMessage(from int64, text string) string {
	return ctxml.Marshal(crossSessionMessage{From: from, Text: text})
}

func commandTags(name, args string) string {
	return ctxml.Marshal([]any{commandName{Text: "/" + name}, commandMessage{Text: name}, commandArgs{Text: args}})
}

// readParts 按 Claude Code 格式封装用户 @ 引用文件的 Read 调用与结果提示.
func readParts(path, content string) []loop.Part {
	input, _ := json.Marshal(map[string]string{"file_path": path})
	return []loop.Part{
		reminderPart("Called the Read tool with the following input: " + string(input)),
		reminderPart("Result of calling the Read tool:\n" + strings.TrimRight(content, "\n")),
	}
}
