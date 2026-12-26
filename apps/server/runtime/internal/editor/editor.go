// Package editor 装配 editor 领域（见 @docs/architecture.md）：维护工作空间目录，沙箱环境变量与执行环境覆盖，并提供 HTTP 入口。
package editor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/editor/api"
	"github.com/ccobcode/ocellus/runtime/internal/editor/gitx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// Store 持久化单个工作空间的目录，沙箱环境变量与执行环境覆盖（各保存方法独立更新对应字段，nil 表示跟随设置页）。
type Store interface {
	WorkspaceConfigs(ctx context.Context) (map[int64]workspace.Config, error)
	WorkspaceConfig(ctx context.Context, workspaceID int64) (c workspace.Config, ok bool, err error)
	SaveWorkspaceDirs(ctx context.Context, workspaceID int64, dir string, extra ...string) error
	SaveWorkspaceEnv(ctx context.Context, workspaceID int64, env *string) error
	SaveWorkspaceEnvironment(ctx context.Context, workspaceID int64, ov workspace.EnvironmentOverride) error
	DeleteWorkspaceConfig(ctx context.Context, workspaceID int64) error
	// WorkspaceBusy 报告工作空间是否存在活跃会话或后台 shell，为真时禁止变更目录。
	WorkspaceBusy(ctx context.Context, workspaceID int64) (bool, error)
}

type Global struct {
	Env, Mode, Image string
}

type Module struct {
	Store      Store
	Workspaces *workspace.Provider
	Global     func() Global
	Status     *gitx.StatusCache
	mu         sync.Mutex // 串行化配置落库与内存生效顺序
}

// Load 启动时将库中各工作空间配置加载到 Workspaces。
func (m *Module) Load(ctx context.Context) error {
	configs, err := m.Store.WorkspaceConfigs(ctx)
	if err != nil {
		return fmt.Errorf("read the workspaces' own settings: %w", err)
	}
	for id, c := range configs {
		if c.Env != nil {
			m.Workspaces.Env.SetWorkspace(id, *c.Env)
		}
		if c.Environment != (workspace.EnvironmentOverride{}) {
			m.Workspaces.Overrides.SetWorkspace(id, c.Environment)
		}
		if len(c.Dirs) > 0 {
			m.Workspaces.External.SetWorkspace(id, c.Dirs[0], c.Dirs[1:]...)
		}
	}
	return nil
}

// Directory 返回工作空间目录列表（首个为默认目录），是否为用户自选及默认目录当前是否存在。
func (m *Module) Directory(workspaceID int64) (paths []string, chosen, exists bool) {
	paths = m.Workspaces.Paths(workspaceID)
	_, chosen = m.Workspaces.External.Get(workspaceID)
	info, err := os.Stat(paths[0])
	return paths, chosen, err == nil && info.IsDir()
}

// CheckDir 校验并返回解引用后的绝对目录路径：须存在且可读写进入，且不可与运行时目录重叠（防沙箱挂载逃逸）。
func (m *Module) CheckDir(path string) (string, error) {
	path = workspace.ExpandHome(strings.TrimSpace(path))
	if path == "" {
		return "", workspace.ErrDirEmpty()
	}
	if !filepath.IsAbs(path) {
		return "", workspace.ErrDirRelative(path)
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", workspace.ErrDirMissing(path)
	}
	if err != nil {
		return "", workspace.ErrDirUnreadable(path, err)
	}
	if !info.IsDir() {
		return "", workspace.ErrDirNotDir(path)
	}
	dir, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", workspace.ErrDirUnreadable(path, err)
	}
	dir = filepath.Clean(dir)
	if runtime := m.runtimeDir(); runtime != "" && (sandbox.Within(dir, runtime) || sandbox.Within(runtime, dir)) {
		return "", workspace.ErrDirRuntime(dir, runtime)
	}
	if err := accessDir(dir); err != nil {
		return "", workspace.ErrDirNoAccess(dir)
	}
	return dir, nil
}

func (m *Module) runtimeDir() string {
	if m.Workspaces == nil || m.Workspaces.Root == "" {
		return ""
	}
	dir := filepath.Dir(m.Workspaces.Root)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Clean(dir)
}

// SetDirs 更新工作空间目录（首个为默认目录，允许含托管目录 files/）并重建沙箱；存在活跃会话或后台命令时返回 ErrWorkspaceBusy。
func (m *Module) SetDirs(ctx context.Context, workspaceID int64, candidates []string) ([]string, error) {
	if len(candidates) == 0 {
		return nil, workspace.ErrDirEmpty()
	}
	if busy, err := m.Store.WorkspaceBusy(ctx, workspaceID); err != nil {
		return nil, err
	} else if busy {
		return nil, workspace.ErrWorkspaceBusy
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	managed := m.Workspaces.ManagedDir(workspaceID)
	var paths []string
	for _, candidate := range candidates {
		dir := managed
		if filepath.Clean(workspace.ExpandHome(strings.TrimSpace(candidate))) == managed {
			if err := os.MkdirAll(managed, 0o755); err != nil {
				return nil, workspace.ErrDirUnreadable(managed, err)
			}
		} else {
			var err error
			if dir, err = m.CheckDir(candidate); err != nil {
				return nil, err
			}
		}
		if !slices.Contains(paths, dir) {
			paths = append(paths, dir)
		}
	}
	if err := m.Store.SaveWorkspaceDirs(ctx, workspaceID, paths[0], paths[1:]...); err != nil {
		return nil, err
	}
	m.Workspaces.External.SetWorkspace(workspaceID, paths[0], paths[1:]...)
	if err := m.Workspaces.Rebuild(ctx, workspaceID); err != nil {
		slog.Warn("workspace directory changed; tear down the old environment", "workspace", workspaceID, "err", err)
	}
	return paths, nil
}

func (m *Module) Env(ctx context.Context, workspaceID int64) (workspace.WorkspaceEnv, error) {
	out := workspace.WorkspaceEnv{Global: m.Global().Env}
	c, _, err := m.Store.WorkspaceConfig(ctx, workspaceID)
	out.Env = c.Env
	return out, err
}

// SaveEnv 校验并保存工作空间沙箱环境变量（nil 表示跟随设置页），下条命令生效。
func (m *Module) SaveEnv(ctx context.Context, workspaceID int64, env *string) error {
	if env != nil {
		if _, _, err := sandbox.ParseEnv(*env); err != nil {
			return fmt.Errorf("%w: environment variables: %s", workspace.ErrInvalidEnvironment, err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Store.SaveWorkspaceEnv(ctx, workspaceID, env); err != nil {
		return err
	}
	if env == nil {
		m.Workspaces.Env.ClearWorkspace(workspaceID)
	} else {
		m.Workspaces.Env.SetWorkspace(workspaceID, *env)
	}
	return nil
}

func (m *Module) Environment(ctx context.Context, workspaceID int64) (workspace.EnvironmentView, error) {
	g := m.Global()
	out := workspace.EnvironmentView{GlobalMode: g.Mode, GlobalImage: g.Image}
	c, _, err := m.Store.WorkspaceConfig(ctx, workspaceID)
	if err != nil {
		return out, err
	}
	out.Environment = c.Environment
	return out, nil
}

// SaveEnvironment 校验并保存工作空间执行环境覆盖（nil 项跟随设置页）：模式、镜像与环境变量下一条命令生效，须知下一轮生效。
func (m *Module) SaveEnvironment(ctx context.Context, workspaceID int64, ov workspace.EnvironmentOverride) error {
	if err := validateOverride(ov); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Store.SaveWorkspaceEnvironment(ctx, workspaceID, ov); err != nil {
		return err
	}
	if ov == (workspace.EnvironmentOverride{}) {
		m.Workspaces.Overrides.ClearWorkspace(workspaceID)
	} else {
		m.Workspaces.Overrides.SetWorkspace(workspaceID, ov)
	}
	m.Workspaces.SandboxChanged(ctx)
	return nil
}

func validateOverride(ov workspace.EnvironmentOverride) error {
	var bad []string
	if ov.Mode != nil && *ov.Mode != "docker" && *ov.Mode != "local" {
		bad = append(bad, "mode must be docker or local")
	}
	if ov.Image != nil && strings.TrimSpace(*ov.Image) == "" {
		bad = append(bad, "the image override is empty (clear the override to follow the settings page)")
	}
	if len(bad) > 0 {
		return fmt.Errorf("%w: %s", workspace.ErrInvalidEnvironment, strings.Join(bad, "; "))
	}
	return nil
}

// Forget 在清理完全部会话后移除已删除工作空间的 editor 配置与沙箱，仅将托管目录交给 discard（用户自选目录保留）。
func (m *Module) Forget(ctx context.Context, workspaceID int64, discard func(path string) error) error {
	m.Workspaces.Env.ClearWorkspace(workspaceID)
	m.Workspaces.Overrides.ClearWorkspace(workspaceID)
	// 先拆沙箱并处置托管目录，成功后再删配置记录以防残留目录丢失归属
	if err := m.Workspaces.Remove(ctx, workspaceID, discard); err != nil {
		return err
	}
	if err := m.Store.DeleteWorkspaceConfig(ctx, workspaceID); err != nil {
		return err
	}
	m.Workspaces.External.ClearWorkspace(workspaceID)
	return nil
}

// WorkspaceIDs 返回存在配置或目录的工作空间 ID，供启动期对账清理。
func (m *Module) WorkspaceIDs(ctx context.Context) []int64 {
	var ids []int64
	if configs, err := m.Store.WorkspaceConfigs(ctx); err != nil {
		slog.Warn("workspace reconcile: read workspace configs", "err", err)
	} else {
		for id := range configs {
			ids = append(ids, id)
		}
	}
	dirs, err := m.Workspaces.IDs()
	if err != nil {
		slog.Warn("workspace reconcile: list workspace directories", "err", err)
	}
	return append(ids, dirs...)
}

// API 构造 editor HTTP 处理器；closing 关闭时断开终端等长连接。
func (m *Module) API(lookup func(ctx context.Context, workspaceID int64) (bool, error), closing <-chan struct{}) *api.Handler {
	return &api.Handler{
		LookupWorkspace: lookup, Workspace: m.Workspaces, Closing: closing,
		WorkspaceEnv: m.Env, SaveWorkspaceEnv: m.SaveEnv,
		WorkspaceEnvironment: m.Environment, SaveWorkspaceEnvironment: m.SaveEnvironment,
		WorkspaceDirectory: m.Directory, SetWorkspaceDirectory: m.SetDirs, CheckDirectory: m.CheckDir,
		Status: m.Status,
	}
}
