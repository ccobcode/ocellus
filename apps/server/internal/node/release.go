package node

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
)

var platformRE = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// InstallScript 为节点安装脚本 (不含机密, 令牌与网关经环境变量传入).
//
//go:embed install.sh
var InstallScript []byte

// Releases 管理中心携带的各平台节点程序 (Dir/ocellus-node_<os>_<arch>), 按文件元数据缓存 SHA-256.
type Releases struct {
	Dir     string
	Version string

	mu   sync.Mutex
	sums map[string]releaseSum
}

type releaseSum struct {
	size int64
	mod  time.Time
	hex  string
}

func (r *Releases) Offered() string {
	if r == nil || r.Version == "" || r.Version == nodeapi.DevVersion {
		return ""
	}
	if names, _ := filepath.Glob(filepath.Join(r.Dir, "ocellus-node_*")); len(names) == 0 {
		return ""
	}
	return r.Version
}

func (r *Releases) Open(goos, goarch string) (*os.File, string, error) {
	if r.Offered() == "" {
		return nil, "", NotFoundError{Msg: "this Ocellus carries no node releases"}
	}
	if !platformRE.MatchString(goos) || !platformRE.MatchString(goarch) {
		return nil, "", invalidf("os and arch are the GOOS and GOARCH of the node, such as linux and amd64")
	}
	name := "ocellus-node_" + goos + "_" + goarch
	f, err := os.Open(filepath.Join(r.Dir, name))
	if os.IsNotExist(err) {
		return nil, "", NotFoundError{Msg: fmt.Sprintf("no node release for %s/%s", goos, goarch)}
	}
	if err != nil {
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.sums[name]; ok && s.size == info.Size() && s.mod.Equal(info.ModTime()) {
		return f, s.hex, nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		_ = f.Close()
		return nil, "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, "", err
	}
	if r.sums == nil {
		r.sums = map[string]releaseSum{}
	}
	s := releaseSum{size: info.Size(), mod: info.ModTime(), hex: hex.EncodeToString(h.Sum(nil))}
	r.sums[name] = s
	return f, s.hex, nil
}
