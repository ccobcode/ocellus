package runstore

import (
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
)

// 仅登记对外可见的团队与会话归属表; 发送去重与定时表属于引擎内部状态.
func init() {
	store.ReportTables(map[string]changes.Fact{
		"agent_teams":         {Topic: changes.TopicAutomators, What: []string{"teams"}},
		"agent_team_sessions": {Topic: changes.TopicAutomators, What: []string{"sessions"}},
	})
}
