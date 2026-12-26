package notification

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// 消息语言，取值与控制台界面语言一致。
const (
	localeEn = "en"
	localeZh = "zh-CN"
)

// words 为消息用词的中英文对照，状态与等级同控制台词表。
var words = map[string][2]string{
	"organization": {"组织", "Organization"},
	"code":         {"编号", "ID"},
	"status":       {"状态", "Status"},
	"targets":      {"目标", "Targets"},

	"critical": {"严重", "Critical"},
	"high":     {"高危", "High"},
	"medium":   {"中危", "Medium"},
	"low":      {"低危", "Low"},

	"draft":          {"草稿", "Draft"},
	"confirmed":      {"已确认", "Confirmed"},
	"dispatched":     {"已派发", "Dispatched"},
	"retesting":      {"复测中", "Retesting"},
	"fixed":          {"已修复", "Fixed"},
	"accepted":       {"已接受", "Accepted"},
	"false_positive": {"误报", "False positive"},

	"open":        {"进行中", "In progress"},
	"met":         {"已达成", "Met"},
	"abandoned":   {"已放弃", "Abandoned"},
	"in_progress": {"进行中", "In progress"},
	"running":     {"进行中", "In progress"},
	"paused":      {"已暂停", "Paused"},
	"unsynced":    {"待宿主建立", "Waiting for the host"},
	"ready":       {"待执行", "Ready"},
	"completed":   {"完成", "Done"},
	"succeeded":   {"完成", "Done"},
	"failed":      {"失败", "Failed"},

	"notice.confirmed": {"漏洞已确认", "Finding confirmed"},
	"notice.fixed":     {"漏洞已修复", "Finding fixed"},
	"notice.reopened":  {"漏洞重新打开", "Finding reopened"},
	"notice.goal":      {"目标已达成", "Goal met"},
	"notice.stopped":   {"工作停止", "Work stopped"},
	"notice.test":      {"测试通知", "Test notification"},
	"notice.testBody":  {"收到这条消息，说明通知渠道可用。", "If you can read this, the notification channel works."},

	"goals":   {"目标（%d）", "Goals (%d)"},
	"tasks":   {"最新任务（%d）", "Latest tasks (%d)"},
	"noTasks": {"没有任务", "No tasks"},
	"noGoals": {"没有目标", "No goals"},
}

// say 返回词条在 locale 下的文字，未登记的词条原样返回。
func say(locale, key string) string {
	w, ok := words[key]
	switch {
	case !ok:
		return key
	case locale == localeZh:
		return w[0]
	}
	return w[1]
}

// titled 拼接 "前缀：标题"，冒号随语言取全角或半角。
func titled(locale, lead, title string) string {
	if locale == localeZh {
		return lead + "：" + title
	}
	return lead + ": " + title
}

// severityMarks 为页眉里表示漏洞等级的 emoji。
var severityMarks = map[string]string{"critical": "🔴", "high": "🟠", "medium": "🟡", "low": "🔵"}

// headed 拼接消息标题：首行为页眉 "🔴 [等级] · Ocellus"，次行为标题。
func headed(locale, mark, label, title string) string {
	return fmt.Sprintf("%s [%s] · Ocellus\n%s", mark, say(locale, label), title)
}

func oneLine(s string, n int) string { return clip(strings.Join(strings.Fields(s), " "), n) }

const (
	maxTitle   = 200
	maxSummary = 1000
	maxTargets = 5
)

// Finding 为漏洞通知所需的现值。
type Finding struct {
	ID             int64
	OrganizationID int64
	Organization   string
	Key            string
	Title          string
	Severity       string
	Status         string
	Summary        string
	Targets        []string
	CreatedAt      time.Time
}

func (f Finding) message(locale string, what FindingEvent) Message {
	lines := []string{
		titled(locale, say(locale, "organization"), f.Organization),
		titled(locale, say(locale, "code"), f.Key),
		titled(locale, say(locale, "status"), say(locale, f.Status)),
	}
	if n := len(f.Targets); n > 0 {
		targets := strings.Join(f.Targets[:min(n, maxTargets)], ", ")
		if n > maxTargets {
			targets += fmt.Sprintf(" (+%d)", n-maxTargets)
		}
		lines = append(lines, titled(locale, say(locale, "targets"), targets))
	}
	if s := strings.TrimSpace(f.Summary); s != "" {
		lines = append(lines, "", clip(s, maxSummary))
	}
	title := titled(locale, say(locale, "notice."+string(what)), oneLine(f.Title, maxTitle))
	return Message{Title: headed(locale, severityMarks[f.Severity], f.Severity, title), Body: strings.Join(lines, "\n")}
}

// Goal 为 Motive 目标在通知中的读数。
type Goal struct {
	ID, Code, Title, Status, Conclusion string
	UpdatedAt, ClosedAt                 time.Time
}

func (g Goal) message(locale, organization string) Message {
	lines := []string{
		titled(locale, say(locale, "organization"), organization),
		titled(locale, say(locale, "code"), g.Code),
	}
	if s := strings.TrimSpace(g.Conclusion); s != "" {
		lines = append(lines, "", clip(s, maxSummary))
	}
	return Message{Title: headed(locale, "✅", "notice.goal", oneLine(g.Title, maxTitle)), Body: strings.Join(lines, "\n")}
}

// Task 为 Motive 任务在通知中的读数。
type Task struct {
	Code, Title, Status  string
	CreatedAt, UpdatedAt time.Time
}

// latestTasks 为工作停止汇报列出的任务条数。
const latestTasks = 10

// Report 为工作停止时的黑板读数，任务次序不限。
type Report struct {
	Goals []Goal
	Tasks []Task
}

// message 列出最新任务与全部目标及各自状态；目标以进行中的在前。
func (r Report) message(locale, organization string) Message {
	item := func(status, code, title string) string {
		return fmt.Sprintf("• [%s] %s %s", say(locale, status), code, oneLine(title, maxTitle))
	}
	tasks := slices.Clone(r.Tasks)
	slices.SortStableFunc(tasks, func(a, b Task) int { return b.CreatedAt.Compare(a.CreatedAt) })
	tasks = tasks[:min(len(tasks), latestTasks)]
	var lines []string
	if len(tasks) == 0 {
		lines = append(lines, say(locale, "noTasks"))
	} else {
		lines = append(lines, fmt.Sprintf(say(locale, "tasks"), len(tasks)))
	}
	for _, t := range tasks {
		lines = append(lines, item(t.Status, t.Code, t.Title))
	}
	lines = append(lines, "")
	if len(r.Goals) == 0 {
		lines = append(lines, say(locale, "noGoals"))
	} else {
		lines = append(lines, fmt.Sprintf(say(locale, "goals"), len(r.Goals)))
	}
	goals := slices.Clone(r.Goals)
	slices.SortStableFunc(goals, func(a, b Goal) int { return cmp.Compare(closedRank(a), closedRank(b)) })
	for _, g := range goals {
		lines = append(lines, item(g.Status, g.Code, g.Title))
	}
	return Message{Title: headed(locale, "⏹️", "notice.stopped", organization), Body: strings.Join(lines, "\n")}
}

func closedRank(g Goal) int {
	if g.Status == "open" {
		return 0
	}
	return 1
}

func testMessage(locale, channel string) Message {
	return Message{Title: headed(locale, "🔔", "notice.test", channel), Body: say(locale, "notice.testBody")}
}
