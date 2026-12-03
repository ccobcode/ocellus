// Package docker 封装本地 Docker Engine 访问: 镜像管理, 受限一次性容器 (RunOnce) 与常驻服务容器 (RunService).
package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/ccobcode/ocellus/runtime/dockersock"
)

var ErrImageRequired = errors.New("image reference is required")

type EngineError struct{ Err error }

func (e EngineError) Error() string { return e.Err.Error() }

func (e EngineError) Unwrap() error { return e.Err }

func (e EngineError) HTTPStatus() int {
	switch {
	case cerrdefs.IsNotFound(e.Err):
		return http.StatusNotFound
	case cerrdefs.IsConflict(e.Err):
		return http.StatusConflict
	case cerrdefs.IsInvalidArgument(e.Err):
		return http.StatusBadRequest
	}
	return http.StatusBadGateway
}

type Status struct {
	Socket            string `json:"socket"`
	Available         bool   `json:"available"`
	ServerVersion     string `json:"server_version,omitempty"`
	OS                string `json:"os,omitempty"`
	Arch              string `json:"arch,omitempty"`
	ContainersRunning int    `json:"containers_running"`
	ContainersTotal   int    `json:"containers_total"`
	ImagesTotal       int    `json:"images_total"`
	Error             string `json:"error,omitempty"`
}

type Image struct {
	ID         string   `json:"id"`
	RepoTags   []string `json:"repo_tags"`
	Size       int64    `json:"size"`
	Created    int64    `json:"created"`
	Containers int64    `json:"containers"`
}

type Container struct {
	ID      string   `json:"id"`
	Names   []string `json:"names"`
	Image   string   `json:"image"`
	State   string   `json:"state"`
	Status  string   `json:"status"`
	Created int64    `json:"created"`
}

type Snapshot struct {
	Status     Status      `json:"status"`
	Images     []Image     `json:"images"`
	Containers []Container `json:"containers"`
}

// Client 封装 Docker Engine 客户端, socket 优先级: DOCKER_SOCKET > socketResolver > dockersock.Resolve.
type Client struct {
	configuredSocket string
	mu               sync.RWMutex
	socketResolver   func() string

	// engineMu 保护按 socket 复用的共享 Engine 客户端.
	engineMu   sync.Mutex
	engine     *client.Client
	engineSock string
}

func NewClient(socket string) *Client {
	return &Client{configuredSocket: strings.TrimSpace(socket)}
}

func (c *Client) SetSocketResolver(fn func() string) {
	c.mu.Lock()
	c.socketResolver = fn
	c.mu.Unlock()
}

func (c *Client) resolveSocket() string {
	if c.configuredSocket != "" {
		return dockersock.Resolve(c.configuredSocket)
	}
	c.mu.RLock()
	fn := c.socketResolver
	c.mu.RUnlock()
	if fn != nil {
		if s := strings.TrimSpace(fn()); s != "" {
			return dockersock.Resolve(s)
		}
	}
	return dockersock.Resolve("")
}

// open 返回按 sock 复用的共享客户端 (调用方禁止 Close); socket 变化时重建并关闭原客户端.
func (c *Client) open(sock string) (*client.Client, error) {
	c.engineMu.Lock()
	defer c.engineMu.Unlock()
	if c.engine != nil && c.engineSock == sock {
		return c.engine, nil
	}
	cli, err := client.New(client.WithHost("unix://" + sock))
	if err != nil {
		return nil, err
	}
	if c.engine != nil {
		_ = c.engine.Close()
	}
	c.engine, c.engineSock = cli, sock
	return cli, nil
}

func (c *Client) Snapshot(ctx context.Context) Snapshot {
	sock := c.resolveSocket()
	out := Snapshot{
		Status:     Status{Socket: sock},
		Images:     []Image{},
		Containers: []Container{},
	}
	if _, err := os.Stat(sock); err != nil {
		out.Status.Error = fmt.Sprintf("docker socket unavailable (%s): %v", sock, err)
		return out
	}
	cli, err := c.open(sock)
	if err != nil {
		out.Status.Error = err.Error()
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	ver, err := cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		out.Status.Error = err.Error()
		return out
	}
	out.Status.Available = true
	out.Status.ServerVersion = ver.Version
	out.Status.OS = ver.Os
	out.Status.Arch = ver.Arch

	if images, err := cli.ImageList(ctx, client.ImageListOptions{}); err == nil {
		for _, img := range images.Items {
			tags := slices.DeleteFunc(slices.Clone(img.RepoTags), func(t string) bool { return t == "" || t == "<none>:<none>" })
			slices.Sort(tags)
			out.Images = append(out.Images, Image{
				ID:         shortID(img.ID),
				RepoTags:   tags,
				Size:       img.Size,
				Created:    img.Created,
				Containers: img.Containers,
			})
		}
		out.Status.ImagesTotal = len(out.Images)
	}

	if containers, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true}); err == nil {
		for _, ctr := range containers.Items {
			if ctr.State == "running" {
				out.Status.ContainersRunning++
			}
			names := make([]string, 0, len(ctr.Names))
			for _, n := range ctr.Names {
				names = append(names, strings.TrimPrefix(n, "/"))
			}
			out.Containers = append(out.Containers, Container{
				ID:      shortID(ctr.ID),
				Names:   names,
				Image:   ctr.Image,
				State:   string(ctr.State),
				Status:  ctr.Status,
				Created: ctr.Created,
			})
		}
		out.Status.ContainersTotal = len(out.Containers)
	}
	return out
}

func (c *Client) Pull(ctx context.Context, imageRef string) error {
	ref := strings.TrimSpace(imageRef)
	if ref == "" {
		return ErrImageRequired
	}
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return EngineError{err}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	resp, err := cli.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err != nil {
		return EngineError{fmt.Errorf("docker pull %s: %w", ref, err)}
	}
	defer resp.Close()
	if err := resp.Wait(ctx); err != nil {
		return EngineError{fmt.Errorf("docker pull %s: %w", ref, err)}
	}
	return nil
}

func (c *Client) RemoveImage(ctx context.Context, imageRef string, force bool) error {
	ref := strings.TrimSpace(imageRef)
	if ref == "" {
		return ErrImageRequired
	}
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return EngineError{err}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := cli.ImageRemove(ctx, ref, client.ImageRemoveOptions{Force: force}); err != nil {
		return EngineError{fmt.Errorf("docker rmi %s: %w", ref, err)}
	}
	return nil
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
