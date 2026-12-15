package plugin

import (
	"context"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"time"
)

// WatchInstalled 轮询安装目录与挂载目录的指纹变化并单插件热重载 (忽略 dist 前端产物);
// 连续两次扫描一致后执行以跨过目录替换间隙, 宿主关闭后返回.
func (h *Manager) WatchInstalled(interval time.Duration) {
	var prev map[string]string
	for ; ; time.Sleep(interval) {
		if h.closedErr() != nil {
			return
		}
		now := h.scan()
		if prev != nil {
			h.syncDirs(prev, now)
		}
		prev = now
	}
}

func (h *Manager) scan() map[string]string {
	out := map[string]string{}
	for _, name := range installedNames(h.cfg.InstallRoot) {
		dir := filepath.Join(h.cfg.InstallRoot, name)
		out[dir] = fingerprint(dir)
	}
	for _, u := range h.snapshot() {
		if u.mounted {
			if _, err := ReadConfig(u.dir); err == nil {
				out[u.dir] = fingerprint(u.dir)
			}
		}
	}
	return out
}

func (h *Manager) syncDirs(prev, now map[string]string) {
	for _, dir := range slices.Sorted(maps.Keys(now)) {
		if print := now[dir]; prev[dir] == print {
			h.syncDir(dir, print)
		}
	}
	for _, u := range h.snapshot() {
		_, was := prev[u.dir]
		_, is := now[u.dir]
		if !u.mounted && !was && !is {
			h.remove(u.id, u.dir)
		}
	}
}

// syncDir 持 reloadMu 二次校验指纹后同步单个插件目录.
func (h *Manager) syncDir(dir, print string) {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	if h.closedErr() != nil || fingerprint(dir) != print {
		return
	}
	units := h.snapshot()
	i := slices.IndexFunc(units, func(u *unit) bool { return u.dir == dir })
	var next unit
	switch {
	case i >= 0 && units[i].print == print:
		return
	case i >= 0:
		next = *units[i]
	default:
		cfg, err := ReadConfig(dir)
		if err != nil {
			return
		}
		if slices.ContainsFunc(units, func(u *unit) bool { return u.id == cfg.ID }) {
			// 同 id 插件已由更高优先级目录加载
			return
		}
		next = unit{id: cfg.ID, dir: dir}
	}
	next.print = print
	if next.disabled {
		h.mu.Lock()
		h.units = with(h.units, &next)
		h.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	p, err := h.load(ctx, dir)
	if err == nil {
		old := next.sidecar
		next.sidecar, next.err = p, nil
		if err = h.apply(ctx, with(units, &next)); err == nil {
			slog.Info("plugin changed, hot reloaded", "plugin", next.id, "dir", dir)
			return
		}
		p.discard()
		next.sidecar = old
	}
	slog.Warn("plugin hot reload failed", "plugin", next.id, "dir", dir, "err", err)
	if next.sidecar == nil {
		next.err, next.failedAt = err, time.Now()
	}
	_ = h.apply(ctx, with(units, &next))
}

// remove 持 reloadMu 确认目录已删除后移除对应已安装插件.
func (h *Manager) remove(id, dir string) {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	if u := h.unitOf(id); u == nil || u.dir != dir || h.closedErr() != nil {
		return
	}
	if _, err := ReadConfig(dir); err == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	if err := h.apply(ctx, without(h.snapshot(), id)); err != nil {
		slog.Warn("remove a deleted plugin", "plugin", id, "dir", dir, "err", err)
		return
	}
	slog.Info("plugin directory deleted, plugin removed", "plugin", id, "dir", dir)
}
