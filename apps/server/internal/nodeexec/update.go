package nodeexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
)

const (
	updateTimeout = 10 * time.Minute
	updateRetry   = 10 * time.Minute
)

// Restart 表示自更新就绪, 调用方需以相同配置重启 Exe.
type Restart struct {
	Exe     string
	Version string
}

func (r *Restart) Error() string {
	return fmt.Sprintf("ocellus-node was updated to %s; run %s again", r.Version, r.Exe)
}

// maybeUpdate 在版本不一致时原子替换可执行文件并返回 Restart (开发态与 Windows 跳过; 下载产物哈希与自身相同时拒绝以防死循环).
// updateMu 串行化并发 426 触发的更新, 避免后到协程中止正在进行的下载.
func (a *agent) maybeUpdate(ctx context.Context) *Restart {
	want := a.c.offered()
	if want == "" || want == a.cfg.Version || a.cfg.Version == "" || a.cfg.Version == nodeapi.DevVersion || runtime.GOOS == "windows" {
		return nil
	}
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	if a.updated != nil || ctx.Err() != nil || time.Now().Before(a.updateAfter) {
		return a.updated
	}
	a.log.Info("updating ocellus-node", "from", a.cfg.Version, "to", want)
	got, err := a.replaceExecutable(ctx)
	if err != nil {
		a.updateAfter = time.Now().Add(updateRetry)
		a.log.Warn("update ocellus-node failed", "to", want, "err", err, "retry_in", updateRetry)
		return nil
	}
	a.updated = &Restart{Exe: a.cfg.Executable, Version: got}
	return a.updated
}

func (a *agent) replaceExecutable(ctx context.Context) (string, error) {
	exe := a.cfg.Executable
	if exe == "" {
		return "", fmt.Errorf("the path of this ocellus-node is unknown")
	}
	info, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	self, err := fileSHA256(exe)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), "."+filepath.Base(exe)+".update-*")
	if err != nil {
		return "", fmt.Errorf("write next to %s: %w", exe, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	dctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	version, sum, err := a.c.download(dctx, runtime.GOOS, runtime.GOARCH, tmp)
	if err == nil && sum == self {
		err = fmt.Errorf("the node release %s that Ocellus carries is this very program (version %s); put the ocellus-node of the same release in its bin/nodes", version, a.cfg.Version)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), info.Mode().Perm()|0o111)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), exe)
	}
	return version, err
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
