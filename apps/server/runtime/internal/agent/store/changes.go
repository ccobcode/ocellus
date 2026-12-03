package store

import (
	"context"
	"regexp"
	"slices"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
)

// Aspect 位掩码表示一次提交变更的会话维度.
type Aspect uint8

const (
	// AspectRow: 会话行字段变更 (含新建与彻底删除).
	AspectRow Aspect = 1 << iota
	// AspectRound: 轮次开始或结束.
	AspectRound
	// AspectQueue: 输入队列变更.
	AspectQueue
	// AspectQuestions: 用户提问变更.
	AspectQuestions
	// AspectShells: 后台 shell 变更.
	AspectShells
	// AspectSchedules: 定时任务变更.
	AspectSchedules
	// AspectSteps: 已完成步骤清单清空.
	AspectSteps
)

// Commit 汇总一次提交 (事务或单条写入) 的变更, 提交后投递给观察者.
type Commit struct {
	Messages []*session.Message
	Changed  map[int64]Aspect
	// Deleted 记录彻底删除的会话 id -> workspace_id (行已删除, 供广播路由).
	Deleted map[int64]int64
	// Events 标记本次提交写入了事件表, 触发 WatchEvents 观察者.
	Events bool
	// Facts 为 runstore 写入登记表产生的变更事实 (见 ReportTables).
	Facts []changes.Fact
}

func (c *Commit) touch(id int64, a Aspect) {
	if c.Changed == nil {
		c.Changed = map[int64]Aspect{}
	}
	c.Changed[id] |= a
}

func (c *Commit) empty() bool {
	return len(c.Messages) == 0 && len(c.Changed) == 0 && len(c.Deleted) == 0 && len(c.Facts) == 0
}

// note 按 (Topic, Workspace, ID) 合并变更事实, What 取并集.
func (c *Commit) note(f changes.Fact) {
	for i, have := range c.Facts {
		if have.Topic == f.Topic && have.Workspace == f.Workspace && have.ID == f.ID {
			for _, w := range f.What {
				if !slices.Contains(have.What, w) {
					c.Facts[i].What = append(c.Facts[i].What, w)
				}
			}
			return
		}
	}
	c.Facts = append(c.Facts, f)
}

var writeTarget = regexp.MustCompile(`(?i)\b(?:INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+(agent_[a-z_]+)`)

var tableFacts sync.Map // table -> changes.Fact

// ReportTables 在包初始化时登记表名与变更事实的映射, 供 runstore 写路径自动上报.
func ReportTables(facts map[string]changes.Fact) {
	for table, f := range facts {
		tableFacts.Store(table, f)
	}
}

func (s *Store) noteWrites(query string) {
	var facts []changes.Fact
	for _, m := range writeTarget.FindAllStringSubmatch(query, -1) {
		if f, ok := tableFacts.Load(m[1]); ok {
			facts = append(facts, f.(changes.Fact))
		}
	}
	if len(facts) > 0 {
		s.changed(func(c *Commit) {
			for _, f := range facts {
				c.note(f)
			}
		})
	}
}

type observer struct {
	mu     sync.RWMutex
	fn     func(Commit)
	events func()
}

func (o *observer) deliver(c Commit) {
	if o == nil {
		return
	}
	o.mu.RLock()
	fn, events := o.fn, o.events
	o.mu.RUnlock()
	if c.Events && events != nil {
		events()
	}
	if fn != nil && !c.empty() {
		fn(c)
	}
}

// Observe 注册提交观察者 (替换当前回调), 在提交 goroutine 内同步调用; 提交结果不确定时仅传入变更方面与事实.
func (s *Store) Observe(fn func(Commit)) {
	s.obs.mu.Lock()
	defer s.obs.mu.Unlock()
	s.obs.fn = fn
}

// WatchEvents 注册事件表写入通知 (nil 退订), 在提交 goroutine 内同步调用, 回调须立即返回.
func (s *Store) WatchEvents(fn func()) {
	s.obs.mu.Lock()
	defer s.obs.mu.Unlock()
	s.obs.events = fn
}

// changed 在事务内缓存在 Commit 中于提交后投递; 连接池单条写入立即投递.
func (s *Store) changed(f func(c *Commit)) {
	if s.log != nil {
		f(s.log)
		return
	}
	var c Commit
	f(&c)
	s.obs.deliver(c)
}

func (s *Store) touch(id int64, a Aspect) {
	s.changed(func(c *Commit) { c.touch(id, a) })
}

func (s *Store) touchAll(ids []int64, a Aspect) {
	if len(ids) == 0 {
		return
	}
	s.changed(func(c *Commit) {
		for _, id := range ids {
			c.touch(id, a)
		}
	})
}

func (s *Store) touchReturned(ctx context.Context, a Aspect, query string, args ...any) ([]int64, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	ids, err := Collect(nil, rows, err, ScanValue[int64])
	if err != nil {
		return nil, err
	}
	s.touchAll(ids, a)
	return ids, nil
}

func (s *Store) touchOne(ctx context.Context, a Aspect, query string, args ...any) error {
	ids, err := s.touchReturned(ctx, a, query, args...)
	if err == nil && len(ids) == 0 {
		return ErrNotFound
	}
	return err
}
