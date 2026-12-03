package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// workspaceDirectory 描述工作空间目录状态; Chosen 表示用户自选目录, Exists 表示默认目录当前存在.
type workspaceDirectory struct {
	Path    string   `json:"path"`
	Ocellus string   `json:"ocellus,omitempty"` // 工作空间数据目录 (workspaces/<id>/), 存放附件与后台命令输出
	Home    string   `json:"home,omitempty"`
	Paths   []string `json:"paths"`
	Chosen  bool     `json:"chosen"`
	Exists  bool     `json:"exists"`
}

// initializeWorkspaceDirectory 初始化工作空间目录, 与文件写入共用入口且不触发沙箱启动.
func (h *Handler) initializeWorkspaceDirectory(w http.ResponseWriter, r *http.Request) {
	if _, _, good := h.root(w, r, true); !good {
		return
	}
	httpx.OK(w, nil)
}

func (h *Handler) getWorkspaceDirectory(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	paths, chosen, exists := h.WorkspaceDirectory(id)
	home, _ := os.UserHomeDir()
	httpx.OK(w, workspaceDirectory{Path: paths[0], Ocellus: h.Workspace.OcellusPath(id, ""), Home: home, Paths: paths, Chosen: chosen, Exists: exists})
}

// setWorkspaceDirectory 更新工作空间目录列表 (首个为默认), 活跃时返回 409.
func (h *Handler) setWorkspaceDirectory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if !h.findWorkspace(w, r.Context(), id) {
		return
	}
	paths, err := h.SetWorkspaceDirectory(r.Context(), id, in.Paths)
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, workspaceDirectory{Path: paths[0], Paths: paths, Chosen: true, Exists: true})
}

// checkDirectory 预检候选目录并返回规范化路径.
func (h *Handler) checkDirectory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if len(in.Paths) == 0 {
		editorErrors.Fail(w, workspace.ErrDirEmpty())
		return
	}
	paths := make([]string, 0, len(in.Paths))
	for _, candidate := range in.Paths {
		path, err := h.CheckDirectory(candidate)
		if err != nil {
			editorErrors.Fail(w, err)
			return
		}
		paths = append(paths, path)
	}
	httpx.OK(w, workspaceDirectory{Path: paths[0], Paths: paths, Chosen: true, Exists: true})
}

// directoryListing 为宿主机目录选择器的列表视图 (按 Prefix 过滤子目录, 校验 Target 可用性及原因).
type directoryListing struct {
	Path       string         `json:"path"`
	Parent     string         `json:"parent"`
	Prefix     string         `json:"prefix,omitempty"`
	Dirs       []dirEntry     `json:"dirs"`
	Target     string         `json:"target"`
	Usable     bool           `json:"usable"`
	Reason     string         `json:"reason,omitempty"`
	ReasonKey  string         `json:"reason_key,omitempty"`
	ReasonArgs map[string]any `json:"reason_args,omitempty"`
}

type dirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// listDirectories 只读列举宿主机目录用于工作空间选目录, 缺省为主目录.
func (h *Handler) listDirectories(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		path = home + string(filepath.Separator)
	}
	listing, err := listDirectory(path, r.URL.Query().Get("hidden") == "1")
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	if _, err := h.CheckDirectory(listing.Target); err != nil {
		listing.Reason = strings.TrimPrefix(err.Error(), workspace.ErrInvalidDirectory.Error()+": ")
		if de := (*workspace.DirectoryError)(nil); errors.As(err, &de) {
			listing.ReasonKey, listing.ReasonArgs = de.ErrorKey()
		}
	} else {
		listing.Usable = true
	}
	httpx.OK(w, listing)
}

func listDirectory(text string, hidden bool) (directoryListing, error) {
	text = workspace.ExpandHome(text)
	if !filepath.IsAbs(text) {
		return directoryListing{}, workspace.ErrDirRelative(text)
	}
	browsing := text[len(text)-1] == filepath.Separator || text[len(text)-1] == '/'
	target := filepath.Clean(text)
	dir, prefix := target, ""
	if !browsing && filepath.Dir(target) != target {
		dir, prefix = filepath.Dir(target), filepath.Base(target)
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return directoryListing{}, workspace.ErrDirMissing(dir)
	case err != nil:
		return directoryListing{}, workspace.ErrDirUnreadable(dir, err)
	case !info.IsDir():
		return directoryListing{}, workspace.ErrDirNotDir(dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return directoryListing{}, workspace.ErrDirUnreadable(dir, err)
	}
	showDot := hidden || strings.HasPrefix(prefix, ".")
	lower := strings.ToLower(prefix)
	dirs := []dirEntry{}
	for _, e := range entries {
		name := e.Name()
		if (!showDot && strings.HasPrefix(name, ".")) || !strings.HasPrefix(strings.ToLower(name), lower) {
			continue
		}
		full := filepath.Join(dir, name)
		if !e.IsDir() {
			if e.Type()&fs.ModeSymlink == 0 {
				continue
			}
			if linked, err := os.Stat(full); err != nil || !linked.IsDir() {
				continue
			}
		}
		dirs = append(dirs, dirEntry{Name: name, Path: full})
	}
	slices.SortFunc(dirs, func(a, b dirEntry) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	return directoryListing{Path: dir, Parent: parent, Prefix: prefix, Dirs: dirs, Target: target}, nil
}
