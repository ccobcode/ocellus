// Command ocellus-workspace 为容器内辅助程序，经 docker exec 提供文件/抓取 RPC，宿主机屏蔽（block），TUN 网卡（tun-setup），回环转发（dial）与网桥中继（bridge-relay）。
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ccobcode/ocellus/runtime/workspace"
)

func main() {
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "block":
		err = block(os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "tun-setup":
		err = tunSetup()
	case len(os.Args) > 1 && os.Args[1] == "dial":
		err = dial(os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "bridge-relay":
		err = bridgeRelay(os.Args[2:])
	default:
		err = workspace.Serve(context.Background(), os.Stdin, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
