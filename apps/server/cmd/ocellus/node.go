package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/wiring"
)

const commandUsage = "usage: ocellus [node create <name>]"

// errUsage 对应退出码 2.
var errUsage = errors.New(commandUsage)

// command 执行 CLI 子命令: 仅连接数据库, 令牌写 stdout, 说明写 stderr.
func command(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) != 3 || args[0] != "node" || args[1] != "create" || strings.TrimSpace(args[2]) == "" {
		return errUsage
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	db, err := pgdb.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	// 经 node.Service 写入流水, 运行中的中心由投递兜底扫描收到 node.created 后刷新路线.
	w := wiring.NewJournal(db, nil)
	n, token, err := node.NewService(db, w, publicOnly{}, nil).Create(ctx, journal.System("cli"), args[2], 1)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "created node %s (id %d); its token is printed once below. Install and start it on the scanning machine with:\n"+
		"  curl -fsSL <Ocellus URL>/api/v1/nodes/install.sh | OCELLUS_NODE_TOKEN=<token> OCELLUS_GATEWAY=<Ocellus URL> sh\n", n.Name, n.ID)
	_, err = fmt.Fprintln(stdout, token)
	return err
}

// publicOnly 仅允许 CLI 在公网平面 (id=1) 建节点.
type publicOnly struct{}

var errCLIPorts = errors.New("the node command creates public nodes only")

func (publicOnly) NetworkExists(context.Context, int64) (bool, error) { return false, errCLIPorts }
