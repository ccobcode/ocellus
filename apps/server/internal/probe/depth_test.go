package probe

import (
	"context"
	"testing"
)

// 派生链深度沿 source_resource_id 数到上限为止, 来源缺失或成环时就地停下.
func TestDerivationDepthStopsAtTheLimit(t *testing.T) {
	ref := func(id int64) *int64 { return &id }
	resources := map[int64]ResourceMeta{1: {ID: 1}}
	for id := int64(2); id <= autoProbeMaxDepth+5; id++ {
		resources[id] = ResourceMeta{ID: id, SourceResourceID: ref(id - 1)}
	}
	resources[100] = ResourceMeta{ID: 100, SourceResourceID: ref(99)} // 来源已删除
	resources[200] = ResourceMeta{ID: 200, SourceResourceID: ref(201)}
	resources[201] = ResourceMeta{ID: 201, SourceResourceID: ref(200)} // 成环
	s := &Service{topo: &fakeTopo{resources: resources}}
	for _, c := range []struct {
		id   int64
		want int
	}{{1, 0}, {3, 2}, {autoProbeMaxDepth + 1, autoProbeMaxDepth}, {autoProbeMaxDepth + 5, autoProbeMaxDepth}, {100, 1}, {200, 1}} {
		got, err := s.derivationDepth(context.Background(), resources[c.id])
		if err != nil || got != c.want {
			t.Errorf("depth(%d) = %d, %v; want %d", c.id, got, err, c.want)
		}
	}
}
