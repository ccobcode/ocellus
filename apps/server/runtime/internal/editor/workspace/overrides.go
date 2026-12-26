package workspace

import (
	"strings"
	"sync"
)

// byWorkspace 为并发安全的按工作空间键值表，零值可用。
type byWorkspace[T any] struct {
	mu sync.Mutex
	m  map[int64]T
}

func (b *byWorkspace[T]) set(id int64, v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[int64]T{}
	}
	b.m[id] = v
}

func (b *byWorkspace[T]) ClearWorkspace(id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, id)
}

func (b *byWorkspace[T]) get(id int64) (T, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.m[id]
	return v, ok
}

// EnvironmentOverrides 维护工作空间级执行环境覆盖（nil 项跟随全局；生效时机见 editor.Module.SaveEnvironment）。
type EnvironmentOverrides struct {
	byWorkspace[EnvironmentOverride]
}

func (o *EnvironmentOverrides) SetWorkspace(id int64, ov EnvironmentOverride) { o.set(id, ov) }

func (o *EnvironmentOverrides) ModeImage(id int64) (mode, image *string) {
	ov, _ := o.get(id)
	return ov.Mode, ov.Image
}

func (o *EnvironmentOverrides) Note(id int64) string {
	ov, _ := o.get(id)
	return trimmed(ov.Prompt)
}

func trimmed(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
