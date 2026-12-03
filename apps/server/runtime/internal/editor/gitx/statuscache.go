package gitx

import (
	"context"
	"sync"
	"time"
)

// StatusTTL 为状态缓存过期上限, 用于兜底捕获 Ocellus 外部进程的文件改动.
const StatusTTL = 15 * time.Second

// StatusCache 按 (workspace, repo) 缓存 git 状态 (见 @docs/runtime/changes.md), 同仓库并发请求串行合并, 零值可用.
type StatusCache struct {
	mu      sync.Mutex
	entries map[statusKey]*statusEntry
}

type statusKey struct {
	workspace int64
	root      string
}

type statusEntry struct {
	compute sync.Mutex // 同仓库串行计算
	status  *Status
	at      time.Time
	// marks 为标脏计数, done 为本次计算开始时的 marks; 二者相等且未过期时缓存有效
	marks, done uint64
}

func (c *StatusCache) entry(workspace int64, root string) *statusEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[statusKey]*statusEntry{}
	}
	k := statusKey{workspace, root}
	e := c.entries[k]
	if e == nil {
		e = &statusEntry{}
		c.entries[k] = e
	}
	return e
}

// Read 在缓存未过期且未被标脏时直接返回, 否则调用 read 重算 (失败不缓存).
func (c *StatusCache) Read(ctx context.Context, workspace int64, root string, read func(context.Context) (*Status, error)) (*Status, error) {
	e := c.entry(workspace, root)
	e.compute.Lock()
	defer e.compute.Unlock()
	c.mu.Lock()
	fresh := e.status != nil && e.done == e.marks && time.Since(e.at) < StatusTTL
	s, marks := e.status, e.marks
	c.mu.Unlock()
	if fresh {
		return s, nil
	}
	s, err := read(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	e.status, e.at, e.done = s, time.Now(), marks
	c.mu.Unlock()
	return s, nil
}

func (c *StatusCache) Dirty(workspace int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if k.workspace == workspace {
			e.marks++
		}
	}
}
