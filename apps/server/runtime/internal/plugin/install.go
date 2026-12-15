package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// pluginPkg 是上传的单 .js 插件包解析结果.
type pluginPkg struct {
	id, name, version string
	description       contrib.Text
	protocol          int               // 插件声明的协议版本 (加载时校验)
	skills            string            // 插件声明的 Skill 目录 (相对路径), 附带文件含该目录时登记进 plugin.json
	entry             []byte            // 剥离标记行后的后端入口代码
	files             map[string][]byte // 相对路径 -> 运行时附带文件 (web/dist/*, prompts/*, skills/* 等)
}

// parsePluginJS 按行解析单 .js 中的 //@ocellus:meta 与 //@ocellus:file 标记, 剥离标记行生成后端入口.
func parsePluginJS(src []byte) (pluginPkg, error) {
	pkg := pluginPkg{files: map[string][]byte{}}
	var body [][]byte
	for _, line := range bytes.Split(src, []byte("\n")) {
		if v, ok := cutMarker(line, "meta"); ok {
			raw, err := base64.StdEncoding.DecodeString(string(v))
			if err != nil {
				return pkg, fmt.Errorf("decode the meta marker: %w", err)
			}
			var m struct {
				ID, Name, Version, Skills string
				Description               contrib.Text
				Protocol                  int
			}
			if err := json.Unmarshal(raw, &m); err != nil {
				return pkg, fmt.Errorf("parse the meta marker: %w", err)
			}
			pkg.id, pkg.name, pkg.version, pkg.description, pkg.protocol, pkg.skills = m.ID, m.Name, m.Version, m.Description, m.Protocol, m.Skills
			continue
		}
		if v, ok := cutMarker(line, "file"); ok {
			rel, enc, found := bytes.Cut(v, []byte(":"))
			if !found {
				return pkg, errors.New("malformed file marker (want relpath:base64)")
			}
			raw, err := base64.StdEncoding.DecodeString(string(enc))
			if err != nil {
				return pkg, fmt.Errorf("decode the file marker %s: %w", rel, err)
			}
			pkg.files[string(rel)] = raw
			continue
		}
		body = append(body, line)
	}
	if pkg.id == "" {
		return pkg, errors.New("the //@ocellus:meta marker or the id is missing (pack the plugin with pack:plugin)")
	}
	pkg.entry = bytes.Join(body, []byte("\n"))
	return pkg, nil
}

func cutMarker(line []byte, name string) ([]byte, bool) {
	prefix := []byte("//@ocellus:" + name + ":")
	if bytes.HasPrefix(line, prefix) {
		return bytes.TrimSpace(line[len(prefix):]), true
	}
	return nil, false
}

// writePluginDir 将 pluginPkg 还原为标准插件目录 (plugin.json, package.json, entry.js 及附带文件), 并按需声明 skills 与 migrations.
func writePluginDir(dest string, pkg pluginPkg) error {
	skills := pkg.skills
	if skills == "" {
		skills = "skills"
	}
	hasSkills, hasMigrations := false, false
	for rel, content := range pkg.files {
		// 附带文件只能是插件目录内的相对路径, 越界 (绝对路径, "..") 直接拒收而非改写
		if !filepath.IsLocal(rel) || rel != filepath.ToSlash(filepath.Clean(rel)) {
			return fmt.Errorf("invalid file path: %s", rel)
		}
		full := filepath.Join(dest, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			return err
		}
		if strings.HasPrefix(rel, skills+"/") {
			hasSkills = true
		}
		if strings.HasPrefix(rel, "migrations/") {
			hasMigrations = true
		}
	}
	manifest := map[string]any{"id": pkg.id, "name": pkg.name, "version": pkg.version, "protocol": pkg.protocol, "entry": "entry.js"}
	if !pkg.description.IsZero() {
		manifest["description"] = pkg.description
	}
	if hasSkills {
		manifest["skills"] = skills
	}
	if hasMigrations {
		manifest["migrations"] = "migrations"
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dest, "plugin.json"), raw, 0o644); err != nil {
		return err
	}
	// 就近 package.json 隔断上级目录的 "type" 声明 (如开发态仓库根的 module), 入口格式由 Node 按语法判定
	if err := os.WriteFile(filepath.Join(dest, "package.json"), []byte(`{}`), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dest, "entry.js"), pkg.entry, 0o644)
}

// install 接收上传的单 .js 插件包, 暂存还原并加载后原地重装配; 任一步失败时回滚目录并保留既有子进程.
func (h *Manager) install(w http.ResponseWriter, r *http.Request) {
	root := h.cfg.InstallRoot
	if root == "" {
		httpx.Fail(w, http.StatusServiceUnavailable, "plugin.noInstallDir", "there is no writable install directory; uploads are not supported", nil)
		return
	}
	// 包上限 64 MB, 放宽读超时至 5 分钟并在读完后加 reloadMu, 避免慢上传阻塞其他插件操作.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Minute))
	src, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpx.Fail(w, http.StatusRequestEntityTooLarge, "request.tooLarge", fmt.Sprintf("the request body is over %d bytes", tooBig.Limit), map[string]any{"limit": tooBig.Limit})
			return
		}
		httpx.Fail(w, http.StatusBadRequest, "request.badBody", "the request body could not be read: "+err.Error(), nil)
		return
	}
	pkg, err := parsePluginJS(src)
	if err != nil {
		httpx.Fail(w, http.StatusBadRequest, "plugin.badPackage", "not a plugin package: "+err.Error(), map[string]any{"error": err.Error()})
		return
	}
	if !ValidID(pkg.id) {
		httpx.Fail(w, http.StatusBadRequest, "plugin.badID", "invalid plugin id (a lowercase letter, then lowercase letters, digits and -): "+pkg.id, map[string]any{"id": pkg.id})
		return
	}
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	if h.closedErr() != nil {
		pluginErrors.Fail(w, errClosing)
		return
	}
	if u := h.unitOf(pkg.id); u != nil && u.mounted {
		httpx.Fail(w, http.StatusConflict, "plugin.mounted", "plugin "+pkg.id+" is mounted; an upload cannot replace it", map[string]any{"id": pkg.id})
		return
	}
	dest := filepath.Join(root, pkg.id)
	keep, undo, err := stagePluginDir(root, dest, pkg)
	if err != nil {
		httpx.Internal(w, fmt.Errorf("write the plugin package: %w", err))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	p, err := h.load(ctx, dest)
	if err != nil {
		undo()
		loadFailed(w, err)
		return
	}
	if err := h.apply(ctx, with(h.snapshot(), &unit{id: pkg.id, dir: dest, sidecar: p, print: fingerprint(dest)})); err != nil {
		p.discard()
		undo()
		loadFailed(w, err)
		return
	}
	keep()
	httpx.OK(w, map[string]any{"id": pkg.id})
}

// 点开头目录用于安装与卸载的原子切换 (.tmp-/.old-/.trash-), 扫描跳过并由启动期 cleanInstallRoot 清理.
const (
	stagingPrefix = ".tmp-"
	oldPrefix     = ".old-"
	trashPrefix   = ".trash-"
)

// stagePluginDir 将 pkg 写入 .tmp-* 后原子切换至 dest (既有目录暂存 .old-*); keep 清理旧版, undo 回滚.
func stagePluginDir(root, dest string, pkg pluginPkg) (keep, undo func(), err error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, nil, err
	}
	tmp, err := os.MkdirTemp(root, stagingPrefix+pkg.id+"-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp) // 仅清理未完成切换的临时目录
	if err := os.Chmod(tmp, 0o755); err != nil {
		return nil, nil, err
	}
	if err := writePluginDir(tmp, pkg); err != nil {
		return nil, nil, err
	}
	old := ""
	if _, err := os.Lstat(dest); err == nil {
		old = filepath.Join(root, oldPrefix+strings.TrimPrefix(filepath.Base(tmp), stagingPrefix))
		if err := os.Rename(dest, old); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		if old != "" {
			_ = os.Rename(old, dest)
		}
		return nil, nil, err
	}
	keep = func() {
		if old != "" {
			_ = os.RemoveAll(old)
		}
	}
	undo = func() {
		_ = os.RemoveAll(dest)
		if old != "" {
			if err := os.Rename(old, dest); err != nil {
				slog.Warn("restore plugin", "dest", dest, "from", old, "err", err)
			}
		}
	}
	return keep, undo, nil
}

// cleanInstallRoot 启动时清理未完成的安装与卸载残留: 删除 .tmp-*/.trash-*, 目标缺失时恢复 .old-*.
func cleanInstallRoot(root string) {
	if root == "" {
		return
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range ents {
		name, path := e.Name(), filepath.Join(root, e.Name())
		switch {
		case strings.HasPrefix(name, stagingPrefix), strings.HasPrefix(name, trashPrefix):
			if err := os.RemoveAll(path); err != nil {
				slog.Warn("remove a leftover plugin directory", "dir", path, "err", err)
			}
		case strings.HasPrefix(name, oldPrefix):
			rest := strings.TrimPrefix(name, oldPrefix)
			i := strings.LastIndex(rest, "-")
			if i <= 0 {
				continue
			}
			dest := filepath.Join(root, rest[:i])
			if _, err := os.Lstat(dest); errors.Is(err, fs.ErrNotExist) {
				if err := os.Rename(path, dest); err != nil {
					slog.Warn("restore a plugin left aside by an unfinished install", "dir", dest, "from", path, "err", err)
				} else {
					slog.Info("plugin restored from an unfinished install", "dir", dest)
				}
				continue
			}
			if err := os.RemoveAll(path); err != nil {
				slog.Warn("remove a leftover plugin directory", "dir", path, "err", err)
			}
		}
	}
}

// uninstall 卸载上传安装的插件: 移入 .trash-* 后原地重装配 (退役相关会话), 成功后删除目录; 挂载插件仅支持停用.
func (h *Manager) uninstall(w http.ResponseWriter, id string) {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	if h.closedErr() != nil {
		pluginErrors.Fail(w, errClosing)
		return
	}
	u := h.unitOf(id)
	if u == nil {
		notInstalled(w, id)
		return
	}
	if u.mounted {
		httpx.Fail(w, http.StatusBadRequest, "plugin.mountedUninstall", "a mounted plugin cannot be uninstalled, only disabled", map[string]any{"id": id})
		return
	}
	trash, err := os.MkdirTemp(h.cfg.InstallRoot, trashPrefix+id+"-")
	if err == nil {
		_ = os.Remove(trash)
		err = os.Rename(u.dir, trash)
	}
	if err != nil {
		httpx.Internal(w, fmt.Errorf("move the plugin directory away: %w", err))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	if err := h.apply(ctx, without(h.snapshot(), id)); err != nil {
		if err := os.Rename(trash, u.dir); err != nil {
			slog.Warn("restore plugin", "dest", u.dir, "from", trash, "err", err)
		}
		pluginErrors.Fail(w, err)
		return
	}
	if err := os.RemoveAll(trash); err != nil {
		slog.Warn("remove an uninstalled plugin directory", "dir", trash, "err", err)
	}
	httpx.OK(w, map[string]any{"id": id})
}

// fingerprint 计算插件目录内容摘要, 跳过 node_modules, .git 与 dist (前端产物由控制台轮询刷新).
func fingerprint(dir string) string {
	sum := sha256.New()
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "dist":
				return fs.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		fmt.Fprintf(sum, "%s\x00%d\x00", rel, len(raw))
		sum.Write(raw)
		return nil
	})
	return hex.EncodeToString(sum.Sum(nil))
}

func underDir(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && filepath.IsLocal(rel)
}
