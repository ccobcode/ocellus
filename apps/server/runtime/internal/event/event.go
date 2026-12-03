// Package event 定义领域事件接口及宿主级事件 (工作空间删除).
package event

// Event 表示领域事件, 订阅者按 EventKind 匹配.
type Event interface {
	EventKind() string
}

const KindWorkspaceDeleted = "workspace.deleted"

// WorkspaceDeleted 表示工作空间已删除, 触发 Agent 模块停止会话并清理工作空间.
type WorkspaceDeleted struct {
	WorkspaceID int64 `json:"workspace_id"`
}

func (WorkspaceDeleted) EventKind() string { return KindWorkspaceDeleted }
