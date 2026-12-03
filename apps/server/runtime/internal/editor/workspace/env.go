package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/remote"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// Workspace 表示已打开的工作空间执行环境 (宿主机或沙箱容器), 供文件工具, 网页抓取, 文件区与源代码管理统一使用 (检查点直接操作宿主机影子仓库).
type Workspace interface {
	Files() fsx.FS                                            // 默认目录根文件系统 (沙箱模式下在容器内执行)
	Fetch(ctx context.Context, url string) (*web.Page, error) // 沿用工作空间侧网络的网页抓取
	Box() *sandbox.Box                                        // 命令与终端执行环境, 无执行环境时为 nil
	Root() *fsx.Root                                          // 工作目录在宿主机上的根
	Ocellus() *fsx.Root                                       // 工作空间数据目录 (workspaces/<id>/) 在宿主机上的根
	OcellusPath(rel string) string                            // 数据目录相对路径在会话侧的绝对路径
}

// Reach 解析会话路径归属 (相对路径基于默认目录, ~ 展开为主目录, 沙箱模式按容器文件系统解析).
func Reach(ws Workspace, path string) (fsx.Spot, error) {
	if ws == nil || ws.Files() == nil {
		return fsx.Spot{}, errors.New("the current workspace has no usable directory")
	}
	return ws.Files().Reach(path)
}

func files(root *fsx.Root, box *sandbox.Box) fsx.FS {
	if root == nil {
		return nil
	}
	if !box.Docker() {
		return root
	}
	return remote.New(helperCall(box), box.Workdir())
}

func fetch(ctx context.Context, box *sandbox.Box, url string) (*web.Page, error) {
	if !box.Docker() {
		return web.Get(ctx, url)
	}
	return remote.Fetch(ctx, helperCall(box), url)
}

func helperCall(box *sandbox.Box) remote.Call {
	return func(ctx context.Context, req remote.Request) (remote.Response, error) {
		in, err := json.Marshal(req)
		if err != nil {
			return remote.Response{}, err
		}
		out, err := box.Helper(ctx, in)
		if err != nil {
			return remote.Response{}, err
		}
		var res remote.Response
		if err := json.Unmarshal(out, &res); err != nil {
			return remote.Response{}, fmt.Errorf("read the workspace helper's answer: %w", err)
		}
		return res, nil
	}
}

// WorkspaceEnv 返回工作空间沙箱环境变量 (Env 为 nil 表示跟随全局) 及当前全局配置.
type WorkspaceEnv struct {
	Env    *string `json:"env"`
	Global string  `json:"global"`
}

// EnvironmentOverride 为工作空间级执行环境覆盖 (nil 项跟随全局; docker socket 仅全局配置).
type EnvironmentOverride struct {
	Mode   *string `json:"mode"`
	Image  *string `json:"image"`
	Prompt *string `json:"prompt"`
}

// Config 为持久化层存储的工作空间配置 (缺省项跟随全局或托管目录).
type Config struct {
	Dirs        []string
	Env         *string
	Environment EnvironmentOverride
}

// EnvironmentView 返回工作空间覆盖配置及当前全局模式与镜像.
type EnvironmentView struct {
	Environment EnvironmentOverride `json:"environment"`
	GlobalMode  string              `json:"global_mode"`
	GlobalImage string              `json:"global_image"`
}
