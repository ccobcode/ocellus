package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/llm"
	"github.com/ccobcode/ocellus/runtime/internal/agent/modelport"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

const defaultIdleStop = 15 * time.Minute

// 沙箱默认配置，首次启动写入数据库；docker socket 留空由沙箱自动探测。
const (
	defaultWorkspaceMode  = "docker"
	defaultWorkspaceImage = "ocellus-sandbox:latest"
)

// DefaultSettings 汇总 harness 与模型适配器的默认配置。
func DefaultSettings() config.Settings {
	h := harness.DefaultConfig()
	d := func(v time.Duration) config.Duration { return config.Duration(v) }
	return config.Settings{
		Assistant: config.AssistantSettings{Name: h.AssistantName},
		Model: config.ModelSettings{
			MaxRetries: llm.DefaultMaxRetries, RequestTimeout: d(llm.DefaultRequestTimeout), IdleTimeout: d(llm.DefaultIdleTimeout),
			Priority: []string{},
		},
		Session: config.SessionSettings{
			MaxConcurrentRounds: h.MaxConcurrentRounds, MaxDepth: h.MaxDepth,
			RoundTimeout: d(h.DefaultRoundTimeout), RoundTimeoutMax: d(h.MaxRoundTimeout),
			MaxTurns: h.DefaultMaxTurns, MaxTurnsMax: h.MaxMaxTurns,
			StopExitWait: d(h.StopExitWait),
		},
		Tool: config.ToolSettings{
			Timeout: d(h.DefaultToolTimeout), TimeoutMax: d(h.MaxToolTimeout),
			HookTimeout: d(h.DefaultHookTimeout), HookTimeoutMax: d(h.MaxHookTimeout),
		},
		Shell: config.ShellSettings{
			BashTimeout: d(h.DefaultBashTimeout), Timeout: d(h.DefaultShellTimeout),
			MaxOutputMB: int(h.MaxShellOutput >> 20), MaxRunning: h.MaxRunningShells, KeepOutputs: h.KeepShellOutputs,
		},
		Sandbox: config.SandboxSettings{
			Mode: defaultWorkspaceMode, Image: defaultWorkspaceImage, IdleStop: d(defaultIdleStop),
		},
	}
}

func harnessConfig(s config.Settings, replyLanguage string) harness.Config {
	t := func(v config.Duration) time.Duration { return time.Duration(v) }
	return harness.Config{
		MaxConcurrentRounds: s.Session.MaxConcurrentRounds, MaxDepth: s.Session.MaxDepth,
		DefaultRoundTimeout: t(s.Session.RoundTimeout), MaxRoundTimeout: t(s.Session.RoundTimeoutMax),
		DefaultMaxTurns: s.Session.MaxTurns, MaxMaxTurns: s.Session.MaxTurnsMax,
		StopExitWait:       t(s.Session.StopExitWait),
		DefaultToolTimeout: t(s.Tool.Timeout), MaxToolTimeout: t(s.Tool.TimeoutMax),
		DefaultHookTimeout: t(s.Tool.HookTimeout), MaxHookTimeout: t(s.Tool.HookTimeoutMax),
		DefaultBashTimeout: t(s.Shell.BashTimeout), DefaultShellTimeout: t(s.Shell.Timeout),
		MaxShellOutput: int64(s.Shell.MaxOutputMB) << 20, MaxRunningShells: s.Shell.MaxRunning, KeepShellOutputs: s.Shell.KeepOutputs,
		MaxToolOutput: harness.DefaultConfig().MaxToolOutput, ReplyLanguage: replyLanguage, AssistantName: s.Assistant.Name,
	}
}

func llmConfig(s config.Settings) modelport.LLMConfig {
	retries := s.Model.MaxRetries
	if retries == 0 {
		retries = -1 // 适配器以 0 表示默认值，负数表示关闭重试
	}
	return modelport.LLMConfig{
		RequestTimeout: time.Duration(s.Model.RequestTimeout), IdleTimeout: time.Duration(s.Model.IdleTimeout), MaxRetries: retries,
	}
}

const maxAssistantName = 32

// validateSettings 校验全部配置项范围及默认值与上限关系，汇总返回所有错误。
func validateSettings(s config.Settings) error {
	var bad []string
	check := func(ok bool, format string, args ...any) {
		if !ok {
			bad = append(bad, fmt.Sprintf(format, args...))
		}
	}
	between := func(name string, v, lo, hi int) {
		check(v >= lo && v <= hi, "%s must be between %d and %d", name, lo, hi)
	}
	upTo := func(name string, v config.Duration, hi time.Duration) {
		check(v > 0 && time.Duration(v) <= hi, "%s must be over 0 and at most %s", name, config.Duration(hi))
	}
	pair := func(name string, def, max config.Duration) {
		check(def > 0 && max > 0, "%s and %s_max must be over 0", name, name)
		check(def <= max, "%s cannot exceed %s_max", name, name)
	}
	intPair := func(name string, def, max int) {
		check((def == -1 || def >= 1) && (max == -1 || max >= 1), "%s and %s_max must be at least 1, or -1 (no limit)", name, name)
		check(def == -1 || max == -1 || def <= max, "%s cannot exceed %s_max", name, name)
	}

	name := s.Assistant.Name
	check(name != "" && name == strings.TrimSpace(name) && !strings.ContainsAny(name, "\r\n") && utf8.RuneCountInString(name) <= maxAssistantName,
		"assistant.name is 1 to %d characters on one line, without leading or trailing spaces", maxAssistantName)

	between("model.max_retries", s.Model.MaxRetries, 0, llm.MaxRetriesCap)
	upTo("model.request_timeout", s.Model.RequestTimeout, llm.MaxRequestTimeout)
	upTo("model.idle_timeout", s.Model.IdleTimeout, llm.MaxIdleTimeout)

	between("session.max_concurrent_rounds", s.Session.MaxConcurrentRounds, 1, 256)
	between("session.max_depth", s.Session.MaxDepth, 1, 10)
	pair("session.round_timeout", s.Session.RoundTimeout, s.Session.RoundTimeoutMax)
	intPair("session.max_turns", s.Session.MaxTurns, s.Session.MaxTurnsMax)
	check(s.Session.StopExitWait > 0, "session.stop_exit_wait must be over 0")

	pair("tool.timeout", s.Tool.Timeout, s.Tool.TimeoutMax)
	pair("tool.hook_timeout", s.Tool.HookTimeout, s.Tool.HookTimeoutMax)

	upTo("shell.bash_timeout", s.Shell.BashTimeout, harness.MaxBashTimeout)
	check(s.Shell.Timeout > 0, "shell.timeout must be over 0")
	between("shell.max_output_mb", s.Shell.MaxOutputMB, 1, 1<<20)
	between("shell.max_running", s.Shell.MaxRunning, 1, 1000)
	between("shell.keep_outputs", s.Shell.KeepOutputs, 1, 10000)

	check(s.Sandbox.IdleStop >= 0, "sandbox.idle_stop cannot be negative")
	check(s.Sandbox.Mode == "docker" || s.Sandbox.Mode == "local", "sandbox.mode is docker (a container per workspace) or local (run directly on the host)")
	check(s.Sandbox.Mode != "docker" || strings.TrimSpace(s.Sandbox.Image) != "", "docker mode needs sandbox.image")
	if _, _, err := sandbox.ParseEnv(s.Sandbox.Env); err != nil {
		bad = append(bad, "sandbox.env: "+err.Error())
	}
	if len(bad) > 0 {
		return fmt.Errorf("%w: %s", config.ErrInvalidSettings, strings.Join(bad, "; "))
	}
	return nil
}

// loadSettings 读取持久化设置，缺失时写入默认值并按默认值补齐缺省字段。
func loadSettings(ctx context.Context, st *store.Store) (config.Settings, error) {
	s := DefaultSettings()
	def, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	raw, err := st.Settings(ctx, def)
	if err != nil {
		return s, fmt.Errorf("read settings: %w", err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("decode the stored settings: %w", err)
	}
	return s, nil
}

func (m *Module) Settings() (current, defaults config.Settings) {
	return *m.settings.Load(), DefaultSettings()
}

// UpdateSettings 在 settingsMu 下拷贝现行设置交由 fn 修改，校验并落库后生效；任一步骤失败均保持原值。
// 副本的 Model.Priority 先克隆：json.Unmarshal 会复用切片底层数组，否则校验失败的更新也会改坏现行设置。
func (m *Module) UpdateSettings(ctx context.Context, fn func(*config.Settings) error) error {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	s := *m.settings.Load()
	s.Model.Priority = slices.Clone(s.Model.Priority)
	if err := fn(&s); err != nil {
		return err
	}
	if err := validateSettings(s); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := m.Store.SaveSettings(ctx, raw); err != nil {
		return err
	}
	m.applySettings(s)
	m.Workspaces.SandboxChanged(ctx)
	return nil
}

// applySettings 将运行设置同步至 Harness，模型端口（调用配置与模型优先级）与沙箱环境变量；启动阶段外需持有 settingsMu。
func (m *Module) applySettings(s config.Settings) {
	m.settings.Store(&s)
	m.Harness.SetConfig(harnessConfig(s, m.replyLanguage))
	m.models.SetLLM(llmConfig(s))
	m.models.SetPriority(s.Model.Priority)
	m.Workspaces.Env.Set(s.Sandbox.Env)
}

func (m *Module) Preferences(ctx context.Context) (config.Preferences, error) {
	return m.Store.Preferences(ctx)
}

// SetReplyLanguage 持久化并生效回复语言，相同值直接跳过写库；非法值返回 config.ErrInvalidPreferences。
func (m *Module) SetReplyLanguage(ctx context.Context, lang string) error {
	if !slices.Contains(config.Languages, lang) {
		return fmt.Errorf("%w: the reply language is one of %s", config.ErrInvalidPreferences, strings.Join(config.Languages, ", "))
	}
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	if lang == m.replyLanguage {
		return nil
	}
	if err := m.Store.SetReplyLanguage(ctx, lang); err != nil {
		return err
	}
	m.replyLanguage = lang
	m.Harness.SetConfig(harnessConfig(*m.settings.Load(), lang))
	return nil
}

// RememberChoice 持久化新建 Agent 顶层会话的默认选项。
func (m *Module) RememberChoice(ctx context.Context, c config.ChoicePatch) error {
	return m.Store.RememberChoice(ctx, c)
}
