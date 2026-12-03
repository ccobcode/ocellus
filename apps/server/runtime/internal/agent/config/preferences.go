package config

import "errors"

// Preferences 存储单部署级个人偏好 (持久化于 agent_preferences).
type Preferences struct {
	// ReplyLanguage 为模型回复语言 (Languages 之一); 空串表示未设定.
	ReplyLanguage string `json:"reply_language"`
	// Choice 为新建 Agent 顶层会话的默认选项.
	Choice
}

var Languages = []string{"en", "zh-CN"}

// Choice 记录模型 ID, 思考模式与推理强度; 空串表示跟随 Role 默认值.
type Choice struct {
	Model    string `json:"model"`
	Thinking string `json:"thinking"`
	Effort   string `json:"effort"`
}

// ChoicePatch 表示偏好更新补丁: nil 保持原值, 空串表示跟随 Role.
type ChoicePatch struct {
	Model, Thinking, Effort *string
}

var ErrInvalidPreferences = errors.New("invalid preferences")
