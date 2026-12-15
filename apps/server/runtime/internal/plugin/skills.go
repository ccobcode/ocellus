package plugin

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// 插件 Skill 暂存于运行时目录 SkillsDir (<root>/<id>/skills/), 供沙箱只读挂载并随重载原子替换.

// stageSkills 将插件目录 dir 下声明的 Skill 目录 rel 经临时目录原子拷贝至 root/<id>/skills 并返回 root/<id>;
// 上一份暂存改名为 .old-* 留待提交后的 pruneSkills 清理, restore 在新实例未能接管时换回上一份.
func stageSkills(root, id, dir, rel string) (dest string, restore func(), err error) {
	if root == "" {
		return "", nil, errors.New("the host has no directory to stage plugin skills in")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp(root, stagingPrefix+id+"-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp) // 仅清理未完成切换的临时目录
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", nil, err
	}
	src, err := pluginPath(dir, rel)
	if err != nil {
		return "", nil, err
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	if err := copySkillTree(base, src, filepath.Join(tmp, "skills"), map[string]bool{}); err != nil {
		return "", nil, err
	}
	dest = filepath.Join(root, id)
	old := ""
	if _, err := os.Lstat(dest); err == nil {
		old = filepath.Join(root, oldPrefix+strings.TrimPrefix(filepath.Base(tmp), stagingPrefix))
		if err := os.Rename(dest, old); err != nil {
			return "", nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		if old != "" {
			_ = os.Rename(old, dest)
		}
		return "", nil, err
	}
	restore = func() {
		if err := os.RemoveAll(dest); err != nil {
			slog.Warn("remove a plugin's rejected skills copy", "dir", dest, "err", err)
			return
		}
		if old != "" {
			if err := os.Rename(old, dest); err != nil {
				slog.Warn("restore the previous copy of a plugin's skills", "dir", dest, "err", err)
			}
		}
	}
	return dest, restore, nil
}

// copySkillTree 递归拷贝目录与普通文件 (保留权限并解引用符号链接以适配沙箱只读挂载), 跳过断链, 循环链接
// 与解析后越出插件目录 base 的链接 (暂存目录只读挂进沙箱, 不得带出宿主文件).
func copySkillTree(base, src, dst string, open map[string]bool) error {
	real, err := filepath.EvalSymlinks(src)
	if errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(dst, 0o755)
	}
	if err != nil {
		return err
	}
	if open[real] || !underDir(base, real) {
		return nil
	}
	open[real] = true
	defer delete(open, real)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		info, err := os.Stat(from)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			err = copySkillTree(base, from, to, open)
		case info.Mode().IsRegular():
			if target, rerr := filepath.EvalSymlinks(from); rerr != nil || !underDir(base, target) {
				continue
			}
			err = copyFile(from, to, info.Mode().Perm()|0o600)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// pruneSkills 持 reloadMu 清理 SkillsRoot 中不属于当前存活插件的残留目录.
func (h *Manager) pruneSkills(units []*unit) {
	root := h.cfg.SkillsRoot
	if root == "" {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("read the plugin skills directory", "dir", root, "err", err)
		}
		return
	}
	keep := map[string]bool{}
	for _, p := range live(units) {
		if p.skills != "" {
			keep[filepath.Base(p.skills)] = true
		}
	}
	for _, e := range entries {
		if keep[e.Name()] {
			continue
		}
		path := filepath.Join(root, e.Name())
		if err := os.RemoveAll(path); err != nil {
			slog.Warn("remove a leftover copy of plugin skills", "dir", path, "err", err)
		}
	}
}
