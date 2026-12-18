// Package api 实现 Agent 模块 HTTP 入口 (鉴权由外层路由中间件完成).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/mcpclient"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/agent/modelport"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	editorapi "github.com/ccobcode/ocellus/runtime/internal/editor/api"
)

// harnessAPI 约束本包依赖的 Harness 方法.
type harnessAPI interface {
	AnswerUserQuestion(ctx context.Context, id int64, answers question.Answers, by string) (*question.Request, error)
	CreateSession(ctx context.Context, p harness.CreateParams) (*session.Session, error)
	Send(ctx context.Context, id int64, p harness.SendParams) error
	Interrupt(ctx context.Context, id int64, onMark harness.OnMark) error
	Compact(ctx context.Context, id int64, instructions string) error
	Retry(ctx context.Context, id int64, onEnqueue harness.OnEnqueue) error
	Fork(ctx context.Context, id int64, before int) (*session.Session, error)
	Rewrite(ctx context.Context, id int64, p harness.RewriteParams) (*session.Session, error)
	Checkpoints(ctx context.Context, id int64) ([]harness.Checkpoint, error)
	RestoreFiles(ctx context.Context, id int64, commit string) (string, error)
	FilesChangedSince(ctx context.Context, id int64, commit string, limit int) ([]string, error)
	DeleteSchedule(ctx context.Context, id int64) error
	Trash(ctx context.Context, id int64) error
	Restore(ctx context.Context, id int64) error
	Delete(ctx context.Context, id int64) error
	Session(ctx context.Context, id int64) (*session.Session, error)
	SessionsByID(ctx context.Context, ids []int64) (map[int64]*session.Session, error)
	Sessions(ctx context.Context, f harness.ListFilter) ([]*session.Session, error)
	SearchSessions(ctx context.Context, f harness.ListFilter) ([]*session.Session, map[int64]harness.MessageMatch, error)
	SearchMessages(ctx context.Context, id int64, query string, limit int) ([]harness.MessageMatch, error)
	MessageTurns(ctx context.Context, id int64) ([]harness.MessageTurn, error)
	CountSessions(ctx context.Context, f harness.ListFilter) (int, error)
	History(ctx context.Context, id int64, after, limit int) ([]session.Message, error)
	HistoryBefore(ctx context.Context, id int64, before, limit int) ([]session.Message, error)
	HistoryRounds(ctx context.Context, id int64, before, rounds, bytes int) ([]session.Message, error)
	HistoryRoundsAfter(ctx context.Context, id int64, after, rounds, bytes int) ([]session.Message, error)
	Steps(ctx context.Context, id int64) ([]*session.Step, error)
	Rounds(ctx context.Context, id int64, from, to int) ([]session.Round, error)
	Subscribe(ctx context.Context, id int64, after int) (<-chan harness.Feedback, error)
	SubscribeWorkspace(ctx context.Context, workspaceID int64) (<-chan harness.Feedback, error)
	CancelInput(ctx context.Context, sessionID, inputID int64) (bool, error)
	CutInInput(ctx context.Context, sessionID, inputID int64) (bool, error)
	CutInInputs(ctx context.Context, sessionID int64) (int64, error)
	StopShell(ctx context.Context, id int64) error
	MoveToBackground(ctx context.Context, sessionID int64) (int, error)
	SetModel(ctx context.Context, id int64, model string) error
	CheckModel(ctx context.Context, model string) error
	ApplyModel(ctx context.Context, model string) (int, error)
	SetThinking(ctx context.Context, id int64, thinking string) error
	SetEffort(ctx context.Context, id int64, effort string) error
	Rename(ctx context.Context, id int64, title string) error
	SetArchived(ctx context.Context, id int64, archived bool) error
	SetInternal(ctx context.Context, id int64, internal bool) error
	RoleInfo(r *contrib.Role) harness.RoleInfo
	SessionMeta(ctx context.Context, id int64) (*harness.SessionMeta, error)
	SessionContext(ctx context.Context, id int64) (*harness.SessionContext, error)
	ModelCalls(ctx context.Context, id int64) ([]harness.ModelCall, error)
	ModelRequest(ctx context.Context, id int64, seq int) (harness.ModelRequest, error)
	CorePrompt(r *contrib.Role) string
	SessionUsage(ctx context.Context, id int64) (*harness.SessionUsage, error)
	UsageAggregates(ctx context.Context, q harness.UsageQuery) ([]harness.UsageAggregate, error)
	ToolCallReport(ctx context.Context, q harness.ToolCallQuery) (*harness.ToolCallReport, error)
	FailedRequests(ctx context.Context, q harness.FailedRequestQuery) ([]harness.FailedRequest, error)
	CountFailedRequests(ctx context.Context, q harness.FailedRequestQuery) (int, error)
	FailedRequest(ctx context.Context, id int64) (*harness.FailedRequest, error)
	BugReports(ctx context.Context, q harness.BugReportQuery) ([]harness.BugReport, error)
	CountBugReports(ctx context.Context) (open, archived int, err error)
	ArchiveBugReport(ctx context.Context, id int64, archived bool) error
	DeleteBugReport(ctx context.Context, id int64) error
	ReportBug(ctx context.Context, sessionID int64, in harness.UserBugReport) (b *harness.BugReport, created bool, err error)
	Activity(ctx context.Context, q harness.ActivityQuery) (*harness.Activity, error)
	Form(ctx context.Context, id int64) (*harness.Form, error)
}

// engine 约束本包依赖的 Automator 引擎方法.
type engine interface {
	Automators() []automator.AutomatorInfo
	Catalog(ctx context.Context) []automator.CatalogTeam
	Teams(ctx context.Context, workspaceID int64) ([]automator.TeamView, error)
	SetRoleOverrides(ctx context.Context, workspaceID, teamID int64, overrides map[string]automator.RoleOverride) (automator.TeamView, error)
	Owners(ctx context.Context, rootSessionIDs []int64) (map[int64]automator.Owner, error)
	OwnerOf(ctx context.Context, sessionID int64) (*automator.Owner, error)
	TeamSessionIDs(ctx context.Context, workspaceID, teamID int64) ([]int64, error)
	PinnedSessions(ctx context.Context, workspaceID int64) ([]int64, error)
	AutomatorSessions(ctx context.Context, automatorID string) ([]int64, error)
	TeamTemplates(ctx context.Context, automatorID string) (*automator.TeamTemplates, error)
	TeamTemplateCall(ctx context.Context, automatorID, op string, params map[string]any) (json.RawMessage, error)
	OnSessionInterrupted(sessionID int64) harness.OnMark
	OnSessionInput(sessionID int64) harness.OnEnqueue
}

// Config 封装运行设置与个人偏好读写端口.
type Config interface {
	Settings() (current, defaults config.Settings)
	// UpdateSettings 在锁内将现行设置拷贝交由 fn 修改并校验落库, 失败时不修改状态.
	UpdateSettings(ctx context.Context, fn func(*config.Settings) error) error
	Preferences(ctx context.Context) (config.Preferences, error)
	SetReplyLanguage(ctx context.Context, lang string) error
	RememberChoice(ctx context.Context, c config.ChoicePatch) error
}

// Deps 是 Handler 的依赖集合; 未标注可选的字段均须提供.
type Deps struct {
	Memories *memory.Store
	Harness  harnessAPI
	Engine   engine
	// UserOf 从鉴权上下文提取用户名 (可选, 缺省为 "user").
	UserOf  func(ctx context.Context) string
	Catalog contrib.Catalog
	// SkillsDir 为外部 Skill 根目录 (运行时目录 skills/).
	SkillsDir string
	Models    *modelport.Port
	MCP       *mcpclient.Manager
	// Closing 在进程关闭时关闭, 用于收尾 SSE 长连接.
	Closing <-chan struct{}
	// LookupWorkspace 查询工作空间存在性与名称.
	LookupWorkspace func(ctx context.Context, workspaceID int64) (automator.WorkspaceInfo, error)
	// WorkspaceIDs 返回宿主的全部工作空间 id, 供 unlisted 过滤清单外工作空间会话.
	WorkspaceIDs func(ctx context.Context) ([]int64, error)
	Config       Config
	Overview     func(ctx context.Context) (*OverviewCounts, error)
	// Developer 标记开发者模式 (OCELLUS_DEVELOPER, 见 developer.go).
	Developer bool
}

// Handler 是 Agent 模块的 HTTP 入口.
type Handler struct {
	Deps

	activityCache activityCache
}

func New(d Deps) *Handler { return &Handler{Deps: d} }

// Routes 注册相对于 /api/v1/agent 的路由.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /memories", h.listMemories)
	mux.HandleFunc("PUT /memories/{name}", h.saveMemory)
	mux.HandleFunc("DELETE /memories/{name}", h.deleteMemory)
	mux.HandleFunc("POST /questions/{questionID}/answer", h.answerUserQuestion)
	mux.HandleFunc("GET /roles", h.listRoles)
	mux.HandleFunc("GET /skills", h.listSkills)
	mux.HandleFunc("POST /skills", h.createSkill)
	mux.HandleFunc("DELETE /skills/{name}", h.deleteSkill)
	mux.HandleFunc("GET /skills/{name}/files", h.listSkillFiles)
	mux.HandleFunc("GET /skills/{name}/file", h.readSkillFile)
	mux.HandleFunc("PUT /skills/{name}/file", h.writeSkillFile)
	mux.HandleFunc("DELETE /skills/{name}/file", h.deleteSkillFile)
	mux.HandleFunc("GET /plugins", h.listPlugins)
	mux.HandleFunc("GET /plugin-views", h.listPluginViews)
	mux.HandleFunc("GET /mention-kinds", h.listMentionKinds)

	mux.HandleFunc("POST /forms", h.startForm)
	mux.HandleFunc("GET /forms", h.latestForm)
	mux.HandleFunc("GET /forms/{id}", h.getForm)
	mux.HandleFunc("GET /sessions", h.listSessions)
	mux.HandleFunc("POST /sessions", h.createSession)
	mux.HandleFunc("GET /sessions/{id}", h.getSession)
	mux.HandleFunc("PATCH /sessions/{id}", h.patchSession)
	mux.HandleFunc("DELETE /sessions/{id}", h.deleteSession)
	mux.HandleFunc("POST /sessions/{id}/restore", h.restoreSession)
	mux.HandleFunc("POST /sessions/{id}/input", h.sendInput)
	mux.HandleFunc("POST /sessions/{id}/interrupt", h.interruptSession)
	mux.HandleFunc("POST /sessions/{id}/compact", h.compact)
	mux.HandleFunc("POST /sessions/{id}/retry", h.retry)
	mux.HandleFunc("POST /sessions/{id}/fork", h.fork)
	mux.HandleFunc("POST /sessions/{id}/rewrite", h.rewrite)
	mux.HandleFunc("GET /sessions/{id}/checkpoints", onSession(h, harnessAPI.Checkpoints))
	mux.HandleFunc("GET /sessions/{id}/checkpoints/{commit}/changes", h.checkpointChanges)
	mux.HandleFunc("POST /sessions/{id}/restore-files", h.restoreFiles)
	mux.HandleFunc("DELETE /schedules/{id}", doSession(h, harnessAPI.DeleteSchedule))
	mux.HandleFunc("GET /sessions/{id}/messages", h.messages)
	mux.HandleFunc("GET /sessions/{id}/search", h.searchMessages)
	mux.HandleFunc("GET /sessions/{id}/turns", onSession(h, harnessAPI.MessageTurns))
	mux.HandleFunc("GET /sessions/{id}/steps", onSession(h, harnessAPI.Steps))
	mux.HandleFunc("GET /sessions/{id}/rounds", h.rounds)
	mux.HandleFunc("DELETE /sessions/{id}/inputs/{inputID}", h.cancelInput)
	mux.HandleFunc("POST /sessions/{id}/inputs/{inputID}/cut-in", h.cutInInput)
	mux.HandleFunc("POST /sessions/{id}/inputs/cut-in", onSession(h, harnessAPI.CutInInputs))
	mux.HandleFunc("GET /sessions/{id}/stream", h.stream)
	mux.HandleFunc("GET /sessions/{id}/meta", h.developerOnly(developerToView, onSession(h, harnessAPI.SessionMeta)))
	mux.HandleFunc("GET /sessions/{id}/context", h.developerOnly(developerToView, onSession(h, harnessAPI.SessionContext)))
	mux.HandleFunc("GET /sessions/{id}/model-calls", h.developerOnly(developerToView, onSession(h, harnessAPI.ModelCalls)))
	mux.HandleFunc("GET /sessions/{id}/model-calls/{seq}/request", h.developerOnly(developerToView, h.modelRequest))
	mux.HandleFunc("GET /sessions/{id}/usage", onSession(h, harnessAPI.SessionUsage))
	mux.HandleFunc("POST /sessions/{id}/background", h.moveToBackground)
	mux.HandleFunc("POST /sessions/{id}/bug-reports", h.reportBug)
	mux.HandleFunc("POST /shells/{id}/stop", h.stopShell)

	mux.HandleFunc("GET /workspaces/{id}/mentions", h.searchMentions)
	mux.HandleFunc("GET /refs", h.refs)
	mux.HandleFunc("GET /workspaces/{id}/stream", h.workspaceStream)
	mux.HandleFunc("GET /teams", h.listCatalogTeams)
	mux.HandleFunc("GET /workspaces/{id}/teams", h.listWorkspaceTeams)
	mux.HandleFunc("PATCH /workspaces/{id}/teams/{teamID}", h.updateWorkspaceTeam)

	// Automator 团队模板与 Role 提示词分层 (见 team.go).
	mux.HandleFunc("GET /automators", h.listAutomators)
	mux.HandleFunc("GET /automators/{automatorID}/templates", h.teamTemplates)
	mux.HandleFunc("POST /automators/{automatorID}/templates", h.developerOnly(developerToEdit, h.createTeamTemplate))
	mux.HandleFunc("GET /automators/{automatorID}/templates/{template}", h.developerOnly(developerToView, h.teamTemplate))
	mux.HandleFunc("PUT /automators/{automatorID}/templates/{template}", h.developerOnly(developerToEdit, h.saveTeamTemplate))
	mux.HandleFunc("DELETE /automators/{automatorID}/templates/{template}", h.deleteTeamTemplate)
	mux.HandleFunc("GET /workspaces/{id}/roles/{role}/prompt-layers", h.developerOnly(developerToView, h.promptLayers))

	mux.HandleFunc("GET /overview", h.getOverview)

	mux.HandleFunc("GET /usage", h.usageReport)
	mux.HandleFunc("GET /tool-calls", h.toolCallReport)
	mux.HandleFunc("GET /activity", h.activity)
	mux.HandleFunc("GET /failed-requests", h.listFailedRequests)
	mux.HandleFunc("GET /failed-requests/{id}", h.getFailedRequest)
	mux.HandleFunc("GET /bug-reports", h.listBugReports)
	mux.HandleFunc("GET /bug-reports/counts", h.countBugReports)
	mux.HandleFunc("PATCH /bug-reports/{id}", h.patchBugReport)
	mux.HandleFunc("DELETE /bug-reports/{id}", h.deleteBugReport)

	mux.HandleFunc("GET /settings", h.getSettings)
	mux.HandleFunc("PATCH /settings", h.patchSettings)
	mux.HandleFunc("POST /settings/docker-images", h.dockerImages)
	mux.HandleFunc("GET /preferences", h.getPreferences)
	mux.HandleFunc("PUT /preferences/reply-language", h.setReplyLanguage)

	mux.HandleFunc("GET /providers", h.listProviders)
	mux.HandleFunc("POST /providers", h.saveProvider)
	mux.HandleFunc("PUT /providers/{id}", h.saveProvider)
	mux.HandleFunc("POST /providers/{id}/apply", h.applyProviderModel)
	mux.HandleFunc("POST /providers/{id}/recover", h.recoverProviderModel)
	mux.HandleFunc("DELETE /providers/{id}", h.deleteProvider)
	mux.HandleFunc("POST /providers/probe", h.probeProvider)

	mux.HandleFunc("GET /mcp-servers", h.listMCPServers)
	mux.HandleFunc("POST /mcp-servers", h.saveMCPServer)
	mux.HandleFunc("PUT /mcp-servers/{id}", h.saveMCPServer)
	mux.HandleFunc("DELETE /mcp-servers/{id}", h.deleteMCPServer)
	mux.HandleFunc("POST /mcp-servers/{id}/reconnect", h.reconnectMCPServer)
	return mux
}

// Handler 返回注入请求语言的 HTTP 入口.
func (h *Handler) Handler() http.Handler { return withRequestLocale(h.Routes()) }

// withRequestLocale 将请求头界面语言写入 ctx, 透传给本地化插件调用.
func withRequestLocale(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l := contrib.RequestLocale(r); l != "" {
			r = r.WithContext(contrib.WithLocale(r.Context(), l))
		}
		next.ServeHTTP(w, r)
	})
}

// localize 按请求语言替换无模板 Automator 的名称与说明.
func (h *Handler) localize(automatorID, locale string, name, description *string) {
	if n, d, found := h.Catalog.AutomatorText(automatorID, locale); found {
		*name, *description = n, d
	}
}

// ---- 响应 ----

// apiErrors 映射领域错误至 HTTP 状态码与词表键 (附加 editorapi.FileErrors);
// 错误自带键与 contrib.CallError 状态码优先.
var apiErrors = append(httpx.Errors{
	{Err: harness.ErrNotFound, Status: http.StatusNotFound, Key: "notFound"},
	{Err: harness.ErrStopped, Status: http.StatusConflict, Key: "session.stopped"},
	{Err: harness.ErrStopping, Status: http.StatusConflict, Key: "session.stopping"},
	{Err: harness.ErrReadOnly, Status: http.StatusConflict, Key: "session.readOnly"},
	{Err: harness.ErrBusy, Status: http.StatusConflict, Key: "session.busy"},
	{Err: harness.ErrTooManyShells, Status: http.StatusConflict, Key: "shell.tooMany"},
	{Err: harness.ErrNoForegroundShell, Status: http.StatusConflict, Key: "shell.noForeground"},
	{Err: harness.ErrWorkspaceBusy, Status: http.StatusConflict, Key: "workspace.busy"},
	{Err: harness.ErrNotRetryable, Status: http.StatusConflict, Key: "session.notRetryable"},
	{Err: harness.ErrNoCheckpoint, Status: http.StatusNotFound, Key: "checkpoint.missing"},
	{Err: harness.ErrNoSuchRole, Status: http.StatusBadRequest, Key: "role.unknown"},
	{Err: harness.ErrNotTopLevel, Status: http.StatusBadRequest, Key: "session.notTopLevel"},
	{Err: harness.ErrRoleRunning, Status: http.StatusConflict, Key: "form.running"},
	{Err: harness.ErrNotForm, Status: http.StatusNotFound, Key: "form.notFound"},
	{Err: harness.ErrEmptyInput, Status: http.StatusBadRequest, Key: "input.empty"},
	{Err: harness.ErrNoWorkspace, Status: http.StatusBadRequest, Key: "workspace.required"},
	{Err: harness.ErrBadAttachment, Status: http.StatusBadRequest, Key: "input.badAttachment"},
	{Err: harness.ErrBadRole, Status: http.StatusBadRequest, Key: "input.badRole"},
	{Err: harness.ErrBadScreen, Status: http.StatusBadRequest, Key: "input.badScreen"},
	{Err: harness.ErrNoSender, Status: http.StatusBadRequest, Key: "input.noSender"},
	{Err: harness.ErrBadForkPoint, Status: http.StatusBadRequest, Key: "fork.badPoint"},
	{Err: harness.ErrNotLastInput, Status: http.StatusConflict, Key: "rewrite.notLast"},
	{Err: harness.ErrNoSuchModel, Status: http.StatusBadRequest, Key: "model.unknown"},
	{Err: harness.ErrEmptyTitle, Status: http.StatusBadRequest, Key: "session.emptyTitle"},
	{Err: harness.ErrBugReportInvalid, Status: http.StatusBadRequest, Key: "bugReport.invalid"},
	{Err: harness.ErrTooManySchedules, Status: http.StatusBadRequest, Key: "schedule.tooMany"},
	{Err: harness.ErrBadCursor, Status: http.StatusBadRequest, Key: "toolCalls.badCursor"},
	{Err: harness.ErrNoModel, Status: http.StatusServiceUnavailable, Key: "model.notConfigured"},
	{Err: harness.ErrClosed, Status: http.StatusServiceUnavailable, Key: "server.closing"},

	{Err: automator.ErrNotFound, Status: http.StatusNotFound, Key: "automator.notFound"},
	{Err: automator.ErrNoTeam, Status: http.StatusNotFound, Key: "automator.noTeam"},
	{Err: automator.ErrNoSuchWorkspace, Status: http.StatusNotFound, Key: "workspace.unknown"},
	{Err: automator.ErrInvalid, Status: http.StatusBadRequest, Key: "invalidInput"},
	{Err: automator.ErrTeamCall, Status: http.StatusBadGateway, Key: "team.callFailed"},
	{Err: automator.ErrTemplateInUse, Status: http.StatusConflict, Key: "team.templateInUse"},

	{Err: question.ErrInvalid, Status: http.StatusBadRequest, Key: "question.invalid"},
	{Err: question.ErrConflict, Status: http.StatusConflict, Key: "question.notAwaiting"},

	{Err: memory.ErrInvalid, Status: http.StatusBadRequest, Key: "memory.invalid"},
	{Err: memory.ErrConflict, Status: http.StatusConflict, Key: "memory.conflict"},

	{Err: mcpclient.ErrInvalid, Status: http.StatusBadRequest, Key: "mcp.invalid", Detail: true},
	{Err: mcpclient.ErrExists, Status: http.StatusConflict, Key: "mcp.exists"},

	{Err: skill.ErrBadName, Status: http.StatusBadRequest, Key: "skill.badName"},
	{Err: skill.ErrInvalid, Status: http.StatusBadRequest, Key: "skill.invalid", Detail: true},
	{Err: skill.ErrBadPath, Status: http.StatusBadRequest, Key: "skill.badPath"},
	{Err: skill.ErrMainFile, Status: http.StatusBadRequest, Key: "skill.mainFile"},
	{Err: skill.ErrExists, Status: http.StatusConflict, Key: "skill.exists"},
	{Err: skill.ErrNotExternal, Status: http.StatusNotFound, Key: "skill.notFound"},

	{Err: config.ErrInvalidSettings, Status: http.StatusBadRequest, Key: "settings.invalid", Detail: true},
	{Err: config.ErrInvalidPreferences, Status: http.StatusBadRequest, Key: "preferences.invalid"},

	{Err: context.DeadlineExceeded, Status: http.StatusGatewayTimeout, Key: "timeout"},
}, editorapi.FileErrors...)

// onSession 封装按路径 id 调用单个 Harness 查询接口的通用处理.
func onSession[T any](h *Handler, fn func(harnessAPI, context.Context, int64) (T, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, valid := httpx.PathID(w, r, "id")
		if !valid {
			return
		}
		v, err := fn(h.Harness, r.Context(), id)
		if err != nil {
			apiErrors.Fail(w, err)
			return
		}
		httpx.OK(w, v)
	}
}

// doSession 同 onSession, 用于无返回值命令.
func doSession(h *Handler, fn func(harnessAPI, context.Context, int64) error) http.HandlerFunc {
	return onSession(h, func(api harnessAPI, ctx context.Context, id int64) (any, error) { return nil, fn(api, ctx, id) })
}

// cancelInput 取消排队中的输入; cancelled=false 表示已被当前轮取走.
func (h *Handler) cancelInput(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	inputID, valid := httpx.PathID(w, r, "inputID")
	if !valid {
		return
	}
	cancelled, err := h.Harness.CancelInput(r.Context(), id, inputID)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]bool{"cancelled": cancelled})
}

// cutInInput 将排队输入提升为当前轮插队输入; 已被取走, 取消或已是插队时返回 409.
func (h *Handler) cutInInput(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	inputID, valid := httpx.PathID(w, r, "inputID")
	if !valid {
		return
	}
	cut, err := h.Harness.CutInInput(r.Context(), id, inputID)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	if !cut {
		httpx.Fail(w, http.StatusConflict, "input.cutInTooLate", "the input was already taken by the model, cancelled, or is already a cut-in", nil)
		return
	}
	httpx.OK(w, map[string]bool{"cut_in": true})
}

// ---- 后台 shell ----

// moveToBackground 将运行中的前台命令转入后台, 返回转入数量.
func (h *Handler) moveToBackground(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	moved, err := h.Harness.MoveToBackground(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]int{"moved": moved})
}

func (h *Handler) stopShell(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if err := h.Harness.StopShell(r.Context(), id); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}

// ---- Role ----

// listRoles 返回 Role 列表 (含实际生效工具集与限额, 支持 q/limit 筛选; 仅开发者模式返回 prompt 原文).
func (h *Handler) listRoles(w http.ResponseWriter, req *http.Request) {
	q := httpx.Query(req)
	f := parseOptionFilter(q)
	if q.Fail(w) {
		return
	}
	locale := contrib.RequestLocale(req)
	type item struct {
		Name           string   `json:"name"`
		DisplayName    string   `json:"display_name"` // 为空时前端回退 Name
		Icon           string   `json:"icon"`         // 插件前端图标键, 为空用通用图标
		Description    string   `json:"description"`
		Prompt         string   `json:"prompt"`
		Tools          []string `json:"tools"`
		Skills         []string `json:"skills"`
		MaxTurns       int      `json:"max_turns"`
		RoundTimeoutMs int64    `json:"round_timeout_ms"`
		// Role 声明的默认模型与推理参数 (空串跟随全局默认).
		Model    string `json:"model"`
		Thinking string `json:"thinking"`
		Effort   string `json:"effort"`
	}
	out := []item{}
	for _, r := range h.Catalog.Roles() {
		skills := []string{}
		for _, s := range h.Catalog.SkillsFor(r, 0) {
			skills = append(skills, s.Name)
		}
		info := h.Harness.RoleInfo(r)
		prompt := r.Prompt
		if !h.Developer {
			prompt = ""
		}
		displayName := info.DisplayName
		if name, found := h.Catalog.RoleDisplayName(r.Name, locale); found {
			displayName = name
		}
		out = append(out, item{
			r.Name, displayName, r.Icon, r.Description, prompt, info.Tools, skills, info.MaxTurns, info.RoundTimeout.Milliseconds(),
			r.Model, r.Thinking, r.Effort,
		})
	}
	httpx.OK(w, filterOptions(out, f, func(it item) []string { return []string{it.Name, it.DisplayName} }))
}

// ---- Session ----

func (h *Handler) listSessions(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	f := parseListFilter(q)
	f.ExcludeRoles = h.hiddenRoles()
	pinned := q.Bool("pinned")
	unlisted := q.Bool("unlisted")
	teamID := q.ID("team_id")
	origin := strings.TrimSpace(q.Get("origin"))
	if origin != "" && origin != "user" && origin != "team" {
		q.Invalid("origin")
	}
	if q.Fail(w) {
		return
	}
	var err error
	if unlisted && h.WorkspaceIDs != nil {
		if f.ExcludeWorkspaceIDs, err = h.WorkspaceIDs(r.Context()); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	switch {
	case pinned:
		if f.IDs, err = h.Engine.PinnedSessions(r.Context(), f.WorkspaceID); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	case origin == "user":
		if f.ExcludeIDs, err = h.Engine.TeamSessionIDs(r.Context(), f.WorkspaceID, 0); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	case origin == "team" || teamID > 0:
		if f.IDs, err = h.Engine.TeamSessionIDs(r.Context(), f.WorkspaceID, teamID); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	// 搜索查询同步返回每个会话最近一条命中消息.
	var list []*session.Session
	var matches map[int64]harness.MessageMatch
	if f.Query != "" {
		list, matches, err = h.Harness.SearchSessions(r.Context(), f)
	} else {
		list, err = h.Harness.Sessions(r.Context(), f)
	}
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	// 当前页未满且非越界空页时直接推导总数, 省去 CountSessions 查询.
	limit, offset := f.Page()
	total := offset + len(list)
	if len(list) >= limit || (len(list) == 0 && offset > 0) {
		if total, err = h.Harness.CountSessions(r.Context(), f); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	views, err := h.sessionViews(r.Context(), list)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	// 按工作空间去重查询名称.
	names := map[int64]string{}
	for i := range views {
		id := views[i].WorkspaceID
		name, found := names[id]
		if !found {
			ws, err := h.LookupWorkspace(r.Context(), id)
			if err != nil {
				apiErrors.Fail(w, err)
				return
			}
			name, names[id] = ws.Name, ws.Name
		}
		views[i].WorkspaceName = name
	}
	for i := range views {
		if m, found := matches[views[i].ID]; found {
			views[i].Match = &sessionMatch{Seq: m.Seq, Role: m.Role, Snippet: snippet(m.Text, f.Query), At: m.At}
		}
	}
	httpx.OK(w, httpx.Page[sessionView]{Items: views, Total: total})
}

// parseListFilter 解析会话列表过滤参数; 非法参数记入 q 返回 400 (避免静默忽略过滤条件).
// deleted=true 仅列回收站, 否则排除回收站; 未指定 workspace_id 时跨全部工作空间查询.
func parseListFilter(q *httpx.Params) harness.ListFilter {
	f := harness.ListFilter{TopLevel: q.Bool("top_level"), Failed: q.Bool("failed"), Deleted: q.Bool("deleted"),
		WorkspaceID: q.ID("workspace_id"), ParentSessionID: q.ID("parent_session_id"), RootSessionID: q.ID("root_session_id")}
	if q.Has("archived") {
		f.Archived = q.Bool("archived")
		f.ExcludeArchived = !f.Archived
	}
	f.Limit, f.Offset = q.Page(defaultSessionPage, maxSessionPage)
	switch q.Get("order") {
	case "":
	case "user_input":
		f.ByUserInput = true
	default:
		q.Invalid("order")
	}
	for _, s := range strings.Split(q.Get("status"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		switch st := session.Status(s); st {
		case session.Running, session.Idle, session.Stopped:
			f.Statuses = append(f.Statuses, st)
		default:
			q.Invalid("status")
		}
	}
	if f.Query = strings.TrimSpace(q.Get("q")); utf8.RuneCountInString(f.Query) > maxQueryRunes {
		q.Invalid("q")
	}
	return f
}

// 会话列表分页默认与上限 (同 store.ListFilter.Page).
const (
	defaultSessionPage = 100
	maxSessionPage     = 500
)

// searchMessages 在单会话内按文本检索消息 (按时间倒序, 至多 maxMessageMatches 条).
func (h *Handler) searchMessages(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) > maxQueryRunes {
		httpx.Fail(w, http.StatusBadRequest, "search.queryTooLong", fmt.Sprintf("q is too long: at most %d characters", maxQueryRunes), map[string]any{"max": maxQueryRunes})
		return
	}
	items := []sessionMatch{}
	if q != "" {
		matches, err := h.Harness.SearchMessages(r.Context(), id, q, maxMessageMatches)
		if err != nil {
			apiErrors.Fail(w, err)
			return
		}
		for _, m := range matches {
			items = append(items, sessionMatch{Seq: m.Seq, Role: m.Role, Snippet: snippet(m.Text, q), At: m.At})
		}
	}
	httpx.OK(w, items)
}

const maxMessageMatches = 200

const maxQueryRunes = 200

// sessionMatch 为搜索命中的消息摘要.
type sessionMatch struct {
	Seq     int       `json:"seq"`
	Role    string    `json:"role"`
	Snippet string    `json:"snippet"`
	At      time.Time `json:"at"`
}

// snippet 从 text 提取包含 query 的摘录 (至多 120 字符, 前留 24 字符, 空白折叠为单空格).
func snippet(text, query string) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	lower, needle := []rune(strings.ToLower(string(runes))), []rune(strings.ToLower(query))
	at := 0
	if len(lower) == len(runes) && len(needle) > 0 {
		for i := 0; i+len(needle) <= len(lower); i++ {
			if string(lower[i:i+len(needle)]) == string(needle) {
				at = i
				break
			}
		}
	}
	start := max(at-24, 0)
	end := min(start+120, len(runes))
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

// createSession 创建顶层 Agent 会话 (仅允许 BaseRole); 模型与推理参数按请求值 -> 个人偏好 -> Role 默认依次回退.
func (h *Handler) createSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID int64   `json:"workspace_id"`
		Role        string  `json:"role"`
		Title       string  `json:"title"`
		Input       string  `json:"input"`
		Screen      string  `json:"screen"`
		Model       *string `json:"model"`
		Thinking    *string `json:"thinking"`
		Effort      *string `json:"effort"`
		Internal    bool    `json:"internal"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if _, found := h.findWorkspace(w, r.Context(), in.WorkspaceID); !found {
		return
	}
	if role := strings.TrimSpace(in.Role); role != "" && role != contrib.BaseRoleName {
		httpx.Fail(w, http.StatusBadRequest, "session.agentOnly", fmt.Sprintf("a new session is a session with the built-in assistant; %s sessions are started by an Automator", role), map[string]any{"role": role})
		return
	}
	in.Role = contrib.BaseRoleName
	if in.Model != nil && strings.TrimSpace(*in.Model) != "" {
		if err := h.Harness.CheckModel(r.Context(), *in.Model); err != nil {
			apiErrors.Fail(w, err)
			return
		}
		h.recoverPicked(r.Context(), *in.Model)
	}
	last, err := h.lastChoice(r.Context())
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	pick := func(own *string, remembered string) string {
		if own != nil {
			return strings.TrimSpace(*own)
		}
		return remembered
	}
	s, err := h.Harness.CreateSession(r.Context(), harness.CreateParams{
		WorkspaceID: in.WorkspaceID, Role: in.Role, Title: in.Title, Input: in.Input, Screen: in.Screen, Sender: "api",
		Model:    pick(in.Model, last.Model),
		Thinking: pick(in.Thinking, last.Thinking),
		Effort:   pick(in.Effort, last.Effort),
		Internal: in.Internal,
	})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	h.rememberChoice(r.Context(), s, config.ChoicePatch{Model: in.Model, Thinking: in.Thinking, Effort: in.Effort})
	httpx.Status(w, http.StatusCreated, sessionView{Session: s})
}

// lastChoice 读取上次为 Agent 会话选用的偏好, 模型已失效时清空.
func (h *Handler) lastChoice(ctx context.Context) (config.Choice, error) {
	p, err := h.Config.Preferences(ctx)
	if err != nil {
		return config.Choice{}, err
	}
	c := p.Choice
	if c.Model != "" && h.Harness.CheckModel(ctx, c.Model) != nil {
		c.Model = ""
	}
	return c, nil
}

// rememberChoice 将顶层 Agent 会话选用的模型与推理参数写入个人偏好 (忽略子会话与插件 Role, 写失败记日志).
func (h *Handler) rememberChoice(ctx context.Context, s *session.Session, c config.ChoicePatch) {
	if c == (config.ChoicePatch{}) || s.ParentSessionID != nil || s.Role != contrib.BaseRoleName {
		return
	}
	trim := func(v *string) *string {
		if v == nil {
			return nil
		}
		t := strings.TrimSpace(*v)
		return &t
	}
	c = config.ChoicePatch{Model: trim(c.Model), Thinking: trim(c.Thinking), Effort: trim(c.Effort)}
	// 脱离请求取消信号, 避免客户端断开中断偏好写入.
	if err := h.Config.RememberChoice(context.WithoutCancel(ctx), c); err != nil {
		slog.Warn("remember the model and reasoning chosen for new Agent sessions", "session", s.ID, "err", err)
	}
}

func (h *Handler) requireWorkspace(w http.ResponseWriter, ctx context.Context, workspaceID int64) bool {
	_, found := h.findWorkspace(w, ctx, workspaceID)
	return found
}

func (h *Handler) workspaceID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return 0, false
	}
	if !h.requireWorkspace(w, r.Context(), id) {
		return 0, false
	}
	return id, true
}

// findWorkspace 校验 workspaceID 非零且存在, 返回工作空间信息 (不存在 404).
func (h *Handler) findWorkspace(w http.ResponseWriter, ctx context.Context, workspaceID int64) (automator.WorkspaceInfo, bool) {
	if workspaceID <= 0 {
		httpx.Required(w, "workspace_id")
		return automator.WorkspaceInfo{}, false
	}
	ws, err := h.LookupWorkspace(ctx, workspaceID)
	if err != nil {
		httpx.Internal(w, err)
		return ws, false
	}
	if !ws.Exists {
		httpx.Fail(w, http.StatusNotFound, "workspace.notFound", fmt.Sprintf("workspace #%d does not exist", workspaceID), map[string]any{"id": workspaceID})
		return ws, false
	}
	return ws, true
}

// patchSession 依次更新会话的 model, thinking, effort (空串恢复跟随 Role), title 与 archived;
// 团队会话禁止归档与改名 (提前返回 409), 后续字段失败不回滚已生效项.
func (h *Handler) patchSession(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Model    *string `json:"model"`
		Thinking *string `json:"thinking"`
		Effort   *string `json:"effort"`
		Title    *string `json:"title"`
		Archived *bool   `json:"archived"`
		Internal *bool   `json:"internal"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Model == nil && in.Thinking == nil && in.Effort == nil && in.Title == nil && in.Archived == nil && in.Internal == nil {
		httpx.Fail(w, http.StatusBadRequest, "session.emptyPatch", "give model, thinking, effort (an empty string follows the Role again), title, archived or internal", nil)
		return
	}
	ctx := r.Context()
	if in.Archived != nil && *in.Archived && h.refuseTeamSession(w, ctx, id, "archive") {
		return
	}
	if in.Title != nil && h.refuseTeamSession(w, ctx, id, "rename") {
		return
	}
	if in.Model != nil {
		if err := h.Harness.SetModel(ctx, id, *in.Model); err != nil {
			apiErrors.Fail(w, err)
			return
		}
		h.recoverPicked(ctx, *in.Model)
	}
	if in.Thinking != nil {
		if err := h.Harness.SetThinking(ctx, id, *in.Thinking); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	if in.Effort != nil {
		if err := h.Harness.SetEffort(ctx, id, *in.Effort); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	// 记录顶层 Agent 会话的模型与推理选择.
	if c := (config.ChoicePatch{Model: in.Model, Thinking: in.Thinking, Effort: in.Effort}); c != (config.ChoicePatch{}) {
		if s, err := h.Harness.Session(ctx, id); err == nil {
			h.rememberChoice(ctx, s, c)
		}
	}
	if in.Title != nil {
		if err := h.Harness.Rename(ctx, id, *in.Title); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	if in.Archived != nil {
		if err := h.Harness.SetArchived(ctx, id, *in.Archived); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	if in.Internal != nil {
		if err := h.Harness.SetInternal(ctx, id, *in.Internal); err != nil {
			apiErrors.Fail(w, err)
			return
		}
	}
	h.writeSession(w, ctx, id)
}

type pluginPane struct {
	Plugin string `json:"plugin"`
	Key    string `json:"key"`
	Label  string `json:"label"`
}

func (h *Handler) listPlugins(w http.ResponseWriter, r *http.Request) {
	locale := contrib.RequestLocale(r)
	out := []pluginPane{}
	for _, p := range h.Catalog.Panes() {
		out = append(out, pluginPane{Plugin: p.Plugin, Key: p.Key, Label: p.Label.In(locale)})
	}
	httpx.OK(w, out)
}

type pluginView struct {
	Plugin    string `json:"plugin"`
	Key       string `json:"key"`
	Label     string `json:"label"`
	SharedTab bool   `json:"shared_tab,omitempty"`
}

func (h *Handler) listPluginViews(w http.ResponseWriter, r *http.Request) {
	locale := contrib.RequestLocale(r)
	out := []pluginView{}
	for _, v := range h.Catalog.Views() {
		out = append(out, pluginView{
			Plugin: v.Plugin, Key: v.Key, Label: v.Label.In(locale),
			SharedTab: v.SharedTab,
		})
	}
	httpx.OK(w, out)
}

func (h *Handler) sendInput(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Text        string   `json:"text"`
		Attachments []string `json:"attachments"`
		Role        string   `json:"role"`       // 缺省 user (非 user 仅开发者模式可用)
		NextRound   bool     `json:"next_round"` // true 排至下轮, false 在当前轮下次模型调用前注入
		Screen      string   `json:"screen"`     // 控制台当前视图上下文 (见 harness.SendParams.Screen)
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Role != "" && in.Role != "user" && !h.Developer {
		developerToSay.fail(w)
		return
	}
	p := harness.SendParams{Text: in.Text, Attachments: in.Attachments, Role: in.Role, Sender: "api", NextRound: in.NextRound, Screen: in.Screen,
		OnEnqueue: h.Engine.OnSessionInput(id)}
	if err := h.Harness.Send(r.Context(), id, p); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, http.StatusAccepted, nil)
}

// interruptSession 中断当前轮; 团队顶层会话在同事务内写入 session.interrupted (早于 Stop 事件).
func (h *Handler) interruptSession(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if err := h.Harness.Interrupt(r.Context(), id, h.Engine.OnSessionInterrupted(id)); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}

// fork 从会话分叉新顶层会话 (before_seq 缺省包含全部已结束轮).
func (h *Handler) fork(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		BeforeSeq *int `json:"before_seq"`
	}
	if r.ContentLength != 0 && !httpx.Decode(w, r, &in) {
		return
	}
	before := -1
	if in.BeforeSeq != nil {
		before = *in.BeforeSeq
	}
	s, err := h.Harness.Fork(r.Context(), id, before)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, http.StatusCreated, sessionView{Session: s}) // 分叉出的顶层会话独立于 Automator
}

// rewrite 改写重发会话末条用户输入并归档原会话 (团队会话返回 409).
func (h *Handler) rewrite(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Seq    *int   `json:"seq"`
		Text   string `json:"text"` // 附件沿用原输入
		Screen string `json:"screen"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Seq == nil {
		httpx.Required(w, "seq")
		return
	}
	if h.refuseTeamSession(w, r.Context(), id, "rewrite") {
		return
	}
	s, err := h.Harness.Rewrite(r.Context(), id, harness.RewriteParams{Seq: *in.Seq, Text: in.Text, Screen: in.Screen})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, http.StatusCreated, sessionView{Session: s})
}

// checkpointChanges 列出工作空间自指定检查点以来的变更文件 (至多 200 条).
func (h *Handler) checkpointChanges(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	files, err := h.Harness.FilesChangedSince(r.Context(), id, r.PathValue("commit"), 200)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, files)
}

// restoreFiles 将工作空间目录恢复至指定检查点快照, 返回恢复前备份 commit.
func (h *Handler) restoreFiles(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Commit string `json:"commit"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	backup, err := h.Harness.RestoreFiles(r.Context(), id, in.Commit)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]string{"backup": backup})
}

// compact 异步触发会话上下文压缩 (受理 202, 运行中返回 409).
func (h *Handler) compact(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Instructions string `json:"instructions"`
	}
	if r.ContentLength != 0 && !httpx.Decode(w, r, &in) {
		return
	}
	if err := h.Harness.Compact(r.Context(), id, in.Instructions); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, http.StatusAccepted, nil)
}

// retry 异步重试最近失败的一轮 (受理 202); 团队顶层会话在入队同事务内写入 session.input.
func (h *Handler) retry(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if err := h.Harness.Retry(r.Context(), id, h.Engine.OnSessionInput(id)); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, http.StatusAccepted, nil)
}

// 按轮翻页默认与上限.
const (
	maxPageRounds    = 50
	defaultPageBytes = 256 << 10
	maxPageBytes     = 4 << 20
)

func (h *Handler) messages(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	q := httpx.Query(r)
	limit, after, before := q.Int("limit", 0), cursor(q, "after"), q.Int("before", -1)
	rounds, bytes := q.Int("rounds", 0), q.Int("bytes", defaultPageBytes)
	if q.Has("after") && q.Has("before") {
		q.Invalid("before") // after 与 before 互斥
	}
	if q.Has("rounds") && (q.Has("limit") || rounds < 1 || rounds > maxPageRounds) {
		q.Invalid("rounds") // rounds 与 limit 互斥
	}
	if bytes < 1024 || bytes > maxPageBytes {
		q.Invalid("bytes")
	}
	if q.Fail(w) {
		return
	}
	var msgs []session.Message
	var err error
	if q.Has("after") && q.Has("rounds") {
		// after 之后最早的 rounds 轮 (按字节预算截在轮边界).
		msgs, err = h.Harness.HistoryRoundsAfter(r.Context(), id, after, rounds, bytes)
	} else if q.Has("after") {
		// after 之后增量拉取.
		msgs, err = h.Harness.History(r.Context(), id, after, limit)
	} else if q.Has("rounds") {
		// before 之前最近的 rounds 轮 (按字节预算截在轮边界).
		msgs, err = h.Harness.HistoryRounds(r.Context(), id, before, rounds, bytes)
	} else {
		// before 之前最近的 limit 条消息 (缺省为最新一页).
		msgs, err = h.Harness.HistoryBefore(r.Context(), id, before, limit)
	}
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	if msgs == nil {
		msgs = []session.Message{}
	}
	s, err := h.Harness.Session(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pageRefsTimeout)
	defer cancel()
	httpx.OK(w, messagePage{Messages: msgs, WorkspaceID: s.WorkspaceID, Refs: h.resolveRefs(ctx, s.WorkspaceID, pageRefs(msgs))})
}

// messagePage 封装单页历史消息 (按 seq 升序) 与限时解析的引用表 (见 refs.go).
type messagePage struct {
	Messages    []session.Message    `json:"messages"`
	WorkspaceID int64                `json:"workspace_id"` // 供插件引用解析作用域及控制台索引
	Refs        map[string]*RefEntry `json:"refs"`
}

// cursor 解析消息 seq 游标 (缺省 -1 表示从头).
func cursor(q *httpx.Params, name string) int {
	v := q.Get(name)
	if v == "" {
		return -1
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < -1 {
		q.Invalid(name)
		return -1
	}
	return n
}

// rounds 返回第 from 到 to 轮 (含端点) 记录.
func (h *Handler) rounds(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	q := httpx.Query(r)
	from, to := q.Int("from", 0), q.Int("to", 0)
	if q.Fail(w) {
		return
	}
	list, err := h.Harness.Rounds(r.Context(), id, from, to)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, list)
}

// stream 提供单会话 SSE 流 (按 after/Last-Event-ID 续传历史并推送实时反馈).
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	q := httpx.Query(r)
	after := cursor(q, "after")
	if q.Fail(w) {
		return
	}
	if v := r.Header.Get("Last-Event-ID"); v != "" && !q.Has("after") {
		if n, err := strconv.Atoi(v); err == nil {
			after = n
		}
	}
	feed, err := h.Harness.Subscribe(r.Context(), id, after)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	h.serveFeed(w, r, feed, nil)
}

// workspaceStream 提供工作空间会话变更 SSE 流 (过滤 hiddenRoles).
func (h *Handler) workspaceStream(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if _, found := h.findWorkspace(w, r.Context(), id); !found {
		return
	}
	feed, err := h.Harness.SubscribeWorkspace(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	hidden := h.hiddenRoles()
	h.serveFeed(w, r, feed, func(fb harness.Feedback) bool { return fb.Session == nil || !slices.Contains(hidden, fb.Session.Role) })
}

// frameOf 序列化反馈帧, 为 session 帧补充团队归属视图 (查询失败时回退原始会话).
func (h *Handler) frameOf(ctx context.Context, fb harness.Feedback) []byte {
	if fb.Kind == "session" && fb.Session != nil {
		view, err := h.sessionViewOf(ctx, fb.Session)
		if err == nil {
			data, _ := json.Marshal(struct {
				harness.Feedback
				Session sessionView `json:"session"`
			}{fb, view})
			return data
		}
		if !errors.Is(err, context.Canceled) { // 订阅断开时取消属正常情况
			slog.Warn("read the automator owner of a session frame", "session", fb.SessionID, "err", err)
		}
	}
	data, _ := json.Marshal(fb)
	return data
}

// serveFeed 将反馈通道写为 SSE (消息帧附带 seq 作为事件 id); keep 非空时过滤输出帧.
func (h *Handler) serveFeed(w http.ResponseWriter, r *http.Request, feed <-chan harness.Feedback, keep func(harness.Feedback) bool) {
	// 监听 h.Closing 以在进程关闭时主动收尾长连接.
	httpx.SSE(w, r, feed, h.Closing, func(w io.Writer, fb harness.Feedback) {
		if keep != nil && !keep(fb) {
			return
		}
		data := h.frameOf(r.Context(), fb)
		if fb.Kind == "message" {
			fmt.Fprintf(w, "id: %d\n", fb.Message.Seq)
		}
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", fb.Kind, data)
	})
}

// ---- 供应商 ----

func (h *Handler) listProviders(w http.ResponseWriter, r *http.Request) {
	list, err := h.Models.Providers(r.Context())
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	type view struct {
		*modelport.Provider
		HasKey bool `json:"has_key"`
		// Faults 按模型 id 列出故障冷却中的模型.
		Faults map[string]modelport.Fault `json:"faults,omitempty"`
	}
	out := make([]view, len(list))
	for i, p := range list {
		out[i] = view{Provider: p, HasKey: p.APIKeyEnc != ""}
		for j := range p.Models {
			if f, down := h.Models.Fault(p, &p.Models[j]); down {
				if out[i].Faults == nil {
					out[i].Faults = map[string]modelport.Fault{}
				}
				out[i].Faults[p.Models[j].ID] = f
			}
		}
	}
	httpx.OK(w, out)
}

// recoverProviderModel 手动解除模型的故障冷却 (如充值之后), 下次调用直接用它.
func (h *Handler) recoverProviderModel(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Model string `json:"model"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if err := h.Models.Recover(r.Context(), modelport.Ref(id, in.Model)); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}

// recoverPicked 在用户明确选定模型 (新会话, 会话改模型, 批量应用) 时解除它的故障冷却: 选了就真用它, 仍然故障再照常接替.
func (h *Handler) recoverPicked(ctx context.Context, model string) {
	if model = strings.TrimSpace(model); model == "" {
		return
	}
	if err := h.Models.Recover(ctx, model); err != nil {
		slog.Warn("recover the picked model", "model", model, "err", err)
	}
}

// saveProvider 新增 (POST) 或更新 (PUT) 供应商配置.
func (h *Handler) saveProvider(w http.ResponseWriter, r *http.Request) {
	var id int64
	if r.PathValue("id") != "" {
		var valid bool
		if id, valid = httpx.PathID(w, r, "id"); !valid {
			return
		}
	}
	var in struct {
		Name    string            `json:"name"`
		Kind    string            `json:"kind"`
		BaseURL string            `json:"base_url"`
		APIKey  *string           `json:"api_key"` // nil 保留原密钥
		Models  []modelport.Model `json:"models"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Kind != "anthropic" && in.Kind != "openai" {
		httpx.Fail(w, http.StatusBadRequest, "provider.badKind", "kind must be anthropic or openai", nil)
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		httpx.Required(w, "name")
		return
	}
	p := &modelport.Provider{ID: id, Name: in.Name, Kind: in.Kind, BaseURL: in.BaseURL, Models: in.Models}
	saved, err := h.Models.SaveProvider(r.Context(), p, in.APIKey)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, saved)
}

// applyProviderModel 将指定供应商下的模型批量应用到所有顶层会话 (下一轮生效).
func (h *Handler) applyProviderModel(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	var in struct {
		Model string `json:"model"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	p, err := h.Models.GetProvider(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	var picked *modelport.Model
	for i := range p.Models {
		if in.Model != "" && p.Models[i].ID == in.Model {
			picked = &p.Models[i]
		}
	}
	if picked == nil {
		httpx.Fail(w, http.StatusBadRequest, "provider.modelNotListed", fmt.Sprintf("model %q is not one of provider %s's models", in.Model, p.Name),
			map[string]any{"model": in.Model, "provider": p.Name})
		return
	}
	ref := modelport.Ref(p.ID, picked.ID)
	h.recoverPicked(r.Context(), ref)
	n, err := h.Harness.ApplyModel(r.Context(), ref)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, struct {
		Sessions int    `json:"sessions"`
		Model    string `json:"model"`
		Name     string `json:"name"`
	}{n, ref, picked.Name})
}

func (h *Handler) deleteProvider(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if err := h.Models.DeleteProvider(r.Context(), id); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}

// probeProvider 使用指定凭据探测供应商可用模型列表.
func (h *Handler) probeProvider(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind       string `json:"kind"`
		BaseURL    string `json:"base_url"`
		APIKey     string `json:"api_key"`
		ProviderID int64  `json:"provider_id"` // 非零且 api_key 为空时复用已保存密钥
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	models, err := h.Models.ProbeModels(ctx, in.Kind, in.BaseURL, in.APIKey, in.ProviderID)
	var upstream *modelport.UpstreamError
	if errors.As(err, &upstream) {
		httpx.Fail(w, http.StatusBadGateway, "provider.probeFailed", err.Error(), map[string]any{"error": err.Error()})
		return
	}
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, models)
}
