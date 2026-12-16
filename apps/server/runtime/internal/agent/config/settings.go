package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Settings 为部署级运行设置 (持久化于 agent_settings); 保存后对新轮生效, 零值按字面生效.
// 除 ModelPriority 切片外均为值类型, 拷贝后改切片前须先克隆 (Module.UpdateSettings 已代为克隆), 否则会改到现行设置的底层数组.
type Settings struct {
	Assistant AssistantSettings `json:"assistant"`
	Model     ModelSettings     `json:"model"`
	Session   SessionSettings   `json:"session"`
	Tool      ToolSettings      `json:"tool"`
	Shell     ShellSettings     `json:"shell"`
	Sandbox   SandboxSettings   `json:"sandbox"`
	// ModelPriority 为模型优先级 (模型引用, 从高到低): 首项即默认模型, 也是模型故障时的接替顺序;
	// 未列出的模型按供应商与模型的配置顺序排在其后, 失效引用读取时忽略 (见 modelport.order).
	ModelPriority []string `json:"model_priority"`
}

// AssistantSettings 配置内置助手 (BaseRole) 的提示词自称与界面显示名.
type AssistantSettings struct {
	Name string `json:"name"`
}

type ModelSettings struct {
	MaxRetries     int      `json:"max_retries"`     // 失败重试次数, 0 关闭重试
	RequestTimeout Duration `json:"request_timeout"` // 单次 LLM 调用总超时 (含流式响应)
	IdleTimeout    Duration `json:"idle_timeout"`    // 流式无新数据空闲超时
}

type SessionSettings struct {
	MaxConcurrentRounds int      `json:"max_concurrent_rounds"` // 并发执行轮上限, 超出排队
	MaxDepth            int      `json:"max_depth"`             // 子会话最大嵌套深度
	RoundTimeout        Duration `json:"round_timeout"`
	RoundTimeoutMax     Duration `json:"round_timeout_max"`
	MaxTurns            int      `json:"max_turns"`      // 单轮默认轮次上限, -1 不限
	MaxTurnsMax         int      `json:"max_turns_max"`  // Role 正数轮次声明的硬上限, -1 不限
	StopExitWait        Duration `json:"stop_exit_wait"` // stop 等待执行单元退出的最长时限, 超时后直接以 stop 结轮
}

type ToolSettings struct {
	Timeout        Duration `json:"timeout"`
	TimeoutMax     Duration `json:"timeout_max"`
	HookTimeout    Duration `json:"hook_timeout"`
	HookTimeoutMax Duration `json:"hook_timeout_max"`
}

type ShellSettings struct {
	BashTimeout Duration `json:"bash_timeout"`  // 前台 Bash 默认转入后台的等待时限
	Timeout     Duration `json:"timeout"`       // 后台 shell 运行时限 (Monitor 独立指定 timeout_ms)
	MaxOutputMB int      `json:"max_output_mb"` // 单条命令输出上限 (MB), 超出强制终止
	MaxRunning  int      `json:"max_running"`   // 单工作空间运行中后台 shell 上限
	KeepOutputs int      `json:"keep_outputs"`  // 单工作空间保留的已结束输出文件数
}

type SandboxSettings struct {
	Mode         string   `json:"mode"`          // docker | local
	Image        string   `json:"image"`         // docker 镜像 (仅 docker 模式)
	DockerSocket string   `json:"docker_socket"` // Docker daemon 本地 socket; 留空由 dockersock.Resolve 自动探测
	IdleStop     Duration `json:"idle_stop"`     // 沙箱闲置停止时限, 0 关闭自动停止
	Env          string   `json:"env"`           // 注入命令的环境变量 (格式见 sandbox.ParseEnv)
}

// Duration 以 Go 时长字符串 (如 30s, 15m, 2h) 编解码 JSON.
type Duration time.Duration

func (d Duration) String() string {
	s := time.Duration(d).String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return fmt.Errorf("write the duration %q like 30s, 15m or 2h", s)
	}
	*d = Duration(v)
	return nil
}

var ErrInvalidSettings = errors.New("invalid settings")
