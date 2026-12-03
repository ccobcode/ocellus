package plugin

import (
	"encoding/json"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// Config 对应插件根目录下的 plugin.json.
type Config struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// Description 为展示用简介, 支持单字符串或 {"en": ..., "zh-CN": ...}.
	Description contrib.Text `json:"description"`
	Protocol    int          `json:"protocol"`
	Entry       string       `json:"entry"`
	Skills      string       `json:"skills"`
	// Migrations 为插件 goose SQL 迁移子目录, 声明后由宿主分配独立 schema.
	Migrations string `json:"migrations"`
}

// Manifest 为插件经 plugin.manifest 返回的声明.
type Manifest struct {
	Agent  AgentContrib  `json:"agent"`
	Window WindowContrib `json:"window"`
}

type AgentContrib struct {
	// Prompt 为所有会话共享的数据与工具说明.
	Prompt     string      `json:"prompt"`
	Tools      []Tool      `json:"tools"`
	Roles      []Role      `json:"roles"`
	Automators []Automator `json:"automators"`
	// Mentions.Kind 写短名, 装配时加 <id>/ 前缀; 索引与解析经 mention.search / mention.resolve 回调插件.
	Mentions []contrib.MentionKind `json:"mentions"`
}

// WindowContrib 声明控制台路由, 顶栏分区与非顶栏详情/弹窗视图.
type WindowContrib struct {
	Routes []Route            `json:"routes"`
	Panes  []contrib.Pane     `json:"panes"`
	Views  []contrib.ViewInfo `json:"views"`
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	ReadOnly    bool            `json:"readOnly"`
	// Base 为真时写工具也加入 BaseRole; 只读工具默认全部加入.
	Base       bool `json:"base"`
	Concurrent bool `json:"concurrent"`
	Timeout    int  `json:"timeout"`
	NoTimeout  bool `json:"noTimeout"`
}

// ToolContract 在 Role 维度重写本插件指定工具给模型看的说明与参数说明 (Params 按 . 路径匹配 schema).
type ToolContract struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Params      map[string]string `json:"params"`
}

type Role struct {
	Name string `json:"name"`
	// DisplayName 为界面显示名, 为空时使用去除插件前缀的 Name.
	DisplayName contrib.Text `json:"displayName"`
	// Icon 为插件前端 bundle 导出的 icons 表键名, 宿主原样透传; 为空时使用通用图标.
	Icon          string         `json:"icon"`
	Description   string         `json:"description"`
	Prompt        string         `json:"prompt"`
	PromptFile    string         `json:"promptFile"`
	ToolRefs      []string       `json:"tools"`
	ToolContracts []ToolContract `json:"toolContracts"`
	Skills        []string       `json:"skills"`
	MaxTurns      int            `json:"maxTurns"`
	RoundTimeout  int64          `json:"roundTimeout"` // 秒
	Model         string         `json:"model"`
	Thinking      string         `json:"thinking"`
	Effort        string         `json:"effort"`
	contracts     []contrib.ToolContract
}

// Automator 声明短 id 与关联 Role 完整名; Team 为真时支持团队模板 (team.*) 与 role.layers.
type Automator struct {
	ID          string       `json:"id"`
	Name        contrib.Text `json:"name"`
	Description contrib.Text `json:"description"`
	Roles       []string     `json:"roles"`
	Team        bool         `json:"team"`
	Rules       []Rule       `json:"rules"`
	Hooks       []Hook       `json:"hooks"`
}

// Rule 定义 Automator 规则; When 仅用于 hook 订阅, 格式为 {"role": "<角色>"}.
type Rule struct {
	Name string          `json:"name"`
	On   Trigger         `json:"on"`
	When json.RawMessage `json:"when"`
}

// Trigger 五选一: hook (tool.completed 可带 tools 过滤), domain, every (秒), wake 或 automator ("action.failed").
type Trigger struct {
	Hook      string   `json:"hook"`
	Tools     []string `json:"tools"`
	Domain    string   `json:"domain"`
	Every     int64    `json:"every"` // 秒
	Wake      bool     `json:"wake"`
	Automator string   `json:"automator"`
}

type Hook struct {
	Name    string `json:"name"`
	Event   string `json:"event"`
	Matcher string `json:"matcher"`
	Timeout int    `json:"timeout"`
}

// Route 声明挂在 /plugins/<id>/<path> 下的 HTTP 路由; 含 workspaces/{id} 段时派生工作空间作用域.
type Route struct {
	Name   string `json:"name"`
	Method string `json:"method"` // GET/POST/...; 缺省 GET
	Path   string `json:"path"`   // 命名空间下的子路径
}

type rpcRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcResponse struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

// rpcError 为 JSON-RPC 错误; Code 为插件可选 HTTP 状态码 (见 contrib.CallError).
type rpcError struct {
	Message string `json:"message"`
	Code    int    `json:"code,omitempty"`
}
