package contrib

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

type Artifact = session.Artifact

// MentionKind 定义插件登记的 @ 引用类型 (@{<plugin>/<short>:key});
// Search 列出最多 limit 个候选项, Resolve 按键批量解析条目 (缺失或越权键省略).
type MentionKind struct {
	// Plugin 由宿主填充; Kind 在清单中为短名, 装配后规范为 <plugin>/<short>.
	Plugin string `json:"-"`
	Kind   string `json:"kind"`
	Label  Text   `json:"label"`
	// View 为点击标签打开的同插件视图 key (实例 id 为条目键); 为空则标签不可点击.
	View string `json:"view"`
	// Pattern 为完整键匹配正则 (以 ^ 开头, $ 结尾), 透传给控制台识别整词标签, 装配时校验.
	Pattern string                                                                                        `json:"pattern"`
	Search  func(ctx context.Context, workspaceID int64, query string, limit int) ([]MentionItem, error)  `json:"-"`
	Resolve func(ctx context.Context, workspaceID int64, keys []string) (map[string]*MentionEntry, error) `json:"-"`
}

// MentionItem 为可引用的条目摘要; Key 须非空且不含花括号与换行.
type MentionItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
}

// MentionEntry 为按键解析的条目: Meta 透传给插件前端渲染标签, Content 附给模型 (字符串原样, 其余编为 JSON).
type MentionEntry struct {
	MentionItem
	Meta    any `json:"meta,omitempty"`
	Content any `json:"-"`
}

// PromptLayer 表示系统提示的一层 (依次为 agent, common:<plugin>, function 与 expert 层), 顺序与实际拼装一致.
type PromptLayer struct {
	Key      string   `json:"key"`
	Title    string   `json:"title"`
	Source   string   `json:"source"`
	Editable bool     `json:"editable"`
	EditHint string   `json:"edit_hint"`
	Text     string   `json:"text"`
	Tools    []string `json:"tools,omitempty"`
}

// Pane 为工作空间左栏的插件扩展分区.
type Pane struct {
	Plugin string `json:"-"`
	Key    string `json:"key"`
	Label  Text   `json:"label"`
}

// ViewInfo 为右侧渲染区的插件视图声明 (按 <plugin>/<key> 命名).
type ViewInfo struct {
	Plugin string `json:"-"`
	Key    string `json:"key"`
	Label  Text   `json:"label"`
	// SharedTab 为 true 时同视图各实例复用单个标签页.
	SharedTab bool `json:"sharedTab"`
}

// CallError 表示插件返回的业务错误; Code 为 0 表示未指定 HTTP 状态码.
type CallError struct {
	Message string
	Code    int
}

func (e *CallError) Error() string { return e.Message }

// HTTPStatus 将 400, 404, 409 透传给调用方, 其余一律映射为 502.
func (e *CallError) HTTPStatus() int {
	switch e.Code {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict:
		return e.Code
	}
	return http.StatusBadGateway
}

// NoAnswer 表示插件未能正常应答宿主调用 (未运行, 崩溃, 取消, 超时或解码失败), HTTP 统一映射为 502 与 plugin.noAnswer.
type NoAnswer struct {
	Plugin string
	Err    error
}

func (e *NoAnswer) Error() string {
	return fmt.Sprintf("plugin %s did not answer: %v", e.Plugin, e.Err)
}
func (e *NoAnswer) Unwrap() error { return e.Err }

func (e *NoAnswer) HTTPStatus() int { return http.StatusBadGateway }

func (e *NoAnswer) ErrorKey() (string, map[string]any) {
	return "plugin.noAnswer", map[string]any{"plugin": e.Plugin}
}
