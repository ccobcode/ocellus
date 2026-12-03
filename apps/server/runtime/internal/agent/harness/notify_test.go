package harness

import (
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 后台任务的通知同 Claude Code 的 <task-notification>: 包在 <system-reminder> 里, 子元素的先后 (task-id, tool-use-id, task-type,
// output-file, status, summary, 再是 result 或 event) 与 summary 的说法照它; shell 的 task id 带 b; <result> 只有回复或输出原文.
// 按标准 XML 编码, 带引号等字符的文字写成 CDATA.
func TestTaskNotificationsFollowClaudeCode(t *testing.T) {
	const (
		lead = "<system-reminder><![CDATA[[SYSTEM NOTIFICATION - NOT USER INPUT]\nThis is an automated background-task event, not a message from the user.]]>\n  <task-notification>\n"
		tail = "\n  </task-notification>\n</system-reminder>"
	)
	el := func(lines ...string) string { return lead + "    " + strings.Join(lines, "\n    ") + tail }
	exit := 3
	sh := &session.Shell{ID: 5, ToolUseID: "toolu_1", Command: "npm test", EndReason: "natural", ExitCode: &exit}
	for _, c := range []struct{ got, want string }{
		{childNotification(&session.Session{ID: 2, ParentToolUseID: "toolu_0", Title: `Probe "API"`, Status: session.Stopped, EndReason: "natural"}, "ok").String(),
			el("<task-id>2</task-id>", "<tool-use-id>toolu_0</tool-use-id>", "<task-type>local_agent</task-type>", "<status>completed</status>",
				"<summary><![CDATA[Agent \"Probe \\\"API\\\"\" finished]]></summary>", "<result><![CDATA[ok]]></result>")},
		{childNotification(&session.Session{ID: 3, Status: session.Stopped, EndReason: "stop"}, "x").String(),
			el("<task-id>3</task-id>", "<task-type>local_agent</task-type>", "<status>stopped</status>", "<summary><![CDATA[Agent \"#3\" was stopped]]></summary>", "<result><![CDATA[x]]></result>")},
		{shellNotification(sh, "/home/u/.ocellus/workspaces/1/shells/5.output", "boom", "").String(),
			el("<task-id>b5</task-id>", "<tool-use-id>toolu_1</tool-use-id>", "<task-type>local_bash</task-type>", "<output-file>/home/u/.ocellus/workspaces/1/shells/5.output</output-file>", "<status>failed</status>",
				"<summary><![CDATA[Background command \"npm test\" failed with exit code 3]]></summary>", "<result><![CDATA[boom]]></result>")},
		{monitorNotice(&session.Shell{ID: 5, ToolUseID: "toolu_1", Description: "watch logs", Monitor: true}, "/home/u/.ocellus/workspaces/1/shells/5.output", []string{"line1", "line2"}, false, 1),
			el("<task-id>b5</task-id>", "<tool-use-id>toolu_1</tool-use-id>", "<task-type>local_bash</task-type>", "<summary><![CDATA[Monitor event: \"watch logs\"]]></summary>", "<event><![CDATA[line1\nline2]]></event>")},
	} {
		if c.got != c.want {
			t.Errorf("notification:\n%s\nwant:\n%s", c.got, c.want)
		}
	}
}

// task id 的写法只有一处: 子会话是会话 id, 后台 shell 带 b; 别的写法认不出.
func TestTaskRefRoundTrips(t *testing.T) {
	for _, ref := range []taskRef{childTask(42), shellTask(17)} {
		if got, ok := parseTaskRef(ref.String()); !ok || got != ref {
			t.Errorf("%s: %+v %v", ref, got, ok)
		}
	}
	for _, bad := range []string{"", "b", "#42", "x17", "b0", "042", "-1", "b17x"} {
		if got, ok := parseTaskRef(bad); ok {
			t.Errorf("%q parsed as %+v", bad, got)
		}
	}
	if childTask(42).Type() != "local_agent" || shellTask(17).Type() != "local_bash" || childTask(1).Kind() != "subagent" || shellTask(1).Kind() != "shell" {
		t.Error("task types")
	}
}
