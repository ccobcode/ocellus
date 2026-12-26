package hook

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/journal"
	ocnode "github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/probe"
)

// fakeRevokeDeps 记下节点反应调到的入口；probeFailures 次 ReleaseNode 先失败。
type fakeRevokeDeps struct {
	mu            sync.Mutex
	surveys       []int64
	routed        int
	probeCalls    int
	probeFailures int
	replans       []int64
	moved         []int64
	failedRes     []int64
	evictedRes    []int64
	autoTriggers  []autoTriggerCall
}

type autoTriggerCall struct {
	resourceID     int64
	onlyUnverified bool
}

func (f *fakeRevokeDeps) ReleaseNode(_ context.Context, _ journal.Actor, nodeID int64, _ string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.surveys = append(f.surveys, nodeID)
	return 0, nil
}

func (f *fakeRevokeDeps) RouteSoon() {
	f.mu.Lock()
	f.routed++
	f.mu.Unlock()
}

type fakeProbes struct{ f *fakeRevokeDeps }

func (p fakeProbes) ReleaseNode(context.Context, journal.Actor, int64, string) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.probeCalls++
	if p.f.probeCalls <= p.f.probeFailures {
		return errors.New("probe store unavailable")
	}
	return nil
}

func (p fakeProbes) ReplanNode(_ context.Context, _ journal.Actor, nodeID int64, _ string) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.replans = append(p.f.replans, nodeID)
	return nil
}

func (fakeProbes) BridgeChanged(context.Context, journal.Actor, probe.BridgeChange) error { return nil }
func (fakeProbes) ReplanResource(context.Context, journal.Actor, int64, string) error     { return nil }
func (p fakeProbes) FailForResource(_ context.Context, _ journal.Actor, id int64) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.failedRes = append(p.f.failedRes, id)
	return nil
}
func (p fakeProbes) AutoTrigger(_ context.Context, _ journal.Actor, id, _ int64, onlyUnverified bool) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	p.f.autoTriggers = append(p.f.autoTriggers, autoTriggerCall{resourceID: id, onlyUnverified: onlyUnverified})
	return nil
}

type fakeBridges struct{ f *fakeRevokeDeps }

func (b fakeBridges) NodeMoved(_ context.Context, nodeID int64) error {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.moved = append(b.f.moved, nodeID)
	return nil
}

func (fakeBridges) CloseOrganizationPool(context.Context, int64) (int, error) { return 0, nil }

func (b fakeBridges) EvictResource(id int64) {
	b.f.mu.Lock()
	defer b.f.mu.Unlock()
	b.f.evictedRes = append(b.f.evictedRes, id)
}

type noNodes struct{}

func (noNodes) List(context.Context) ([]ocnode.Node, error) { return nil, nil }

// 节点吊销的几个反应（忘掉经它学到的路线，退回测绘任务，退回探针，重算锁定的探针）各是一个订阅者：一个连续失败时它单独退避重试，别的照常
// 完成。换平面时一样退回它持有的全部工作，并忘掉学到的路线。
func TestNodeReactionsRunAndRetryIndependently(t *testing.T) {
	db := openDB(t)
	f := &fakeRevokeDeps{probeFailures: 2}
	hub := rt.NewChangesHub()
	t.Cleanup(hub.Close)
	d := newDeliverer(journal.NewQueue(db), hub, "test.motive."+uniq(), reactions)
	d.scan = 50 * time.Millisecond
	d.backoff = func(int) time.Duration { return 10 * time.Millisecond }
	w := journal.NewWriter(db, routes(d.motive, reactions, nil), d)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		d.Run(ctx, nil, ReactionDeps{Nodes: noNodes{}, Bridges: fakeBridges{f}, Surveys: f, Probes: fakeProbes{f}})
	})
	t.Cleanup(func() { cancel(); wg.Wait() })

	nodeID := 1<<40 + rand.Int64N(1<<40)
	if err := w.InTx(context.Background(), func(tx *journal.Tx) error {
		tx.Record(journal.Entry{Kind: journal.KindNode, EntityID: journal.ID(nodeID), Op: journal.OpRevoked, Actor: journal.User("admin")})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the revoke reactions", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.surveys) == 1 && len(f.replans) == 1 && f.probeCalls == 3
	})
	f.mu.Lock()
	if f.routed != 1 || len(f.moved) != 1 {
		t.Fatalf("revoke: routed %d, routes forgotten for %v (want one node)", f.routed, f.moved)
	}
	f.mu.Unlock()

	if err := w.InTx(context.Background(), func(tx *journal.Tx) error {
		tx.Record(journal.Entry{Kind: journal.KindNode, EntityID: journal.ID(nodeID), Op: journal.OpUpdated, Actor: journal.User("admin"),
			Detail: map[string]any{"network_id": map[string]any{"from": 1, "to": 2}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the plane switch reactions", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.surveys) == 2 && len(f.moved) == 2 && len(f.replans) == 2
	})

	resID := 1<<40 + rand.Int64N(1<<40)
	mergedID := resID + 1
	for _, entry := range []journal.Entry{
		// 归并删掉的资源（merged_into）不让探针失败：它的探针已由归并交给留下的资源。排在前面，订阅方按流水顺序处理。
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(mergedID), Op: journal.OpDeleted,
			Actor: journal.User("admin"), Detail: map[string]any{"merged_into": resID, "label": "Twin"}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpUpdated,
			Actor: journal.User("admin"), Detail: map[string]any{"fields": []string{"title"}}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpUpdated,
			Actor: journal.User("admin"), Detail: map[string]any{"fields": []string{"network_id"}}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpUpdated,
			Actor: journal.User("admin"), Detail: map[string]any{"fields": []string{"route"}}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpUpdated,
			Actor: journal.User("admin"), Detail: map[string]any{"fields": []string{"route"}, "route_cleared": true}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpUpdated,
			Actor: probe.BackfillActor(9), Detail: map[string]any{"fields": []string{"host_id"}}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpCreated,
			Actor: probe.BackfillActor(9), Detail: map[string]any{}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpUpdated,
			Actor: journal.User("admin"), Detail: map[string]any{"fields": []string{"secret"}}},
		{OrganizationID: 1, Kind: journal.KindResource, EntityID: journal.ID(resID), Op: journal.OpDeleted,
			Actor: journal.User("admin"), Detail: map[string]any{"label": "Jump"}},
	} {
		if err := w.InTx(context.Background(), func(tx *journal.Tx) error {
			tx.Record(entry)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "resource delete, pool eviction and auto-probe reactions", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		var fails, evicts, autoAny, autoUnverified int
		for _, id := range f.failedRes {
			switch id {
			case resID:
				fails++
			case mergedID:
				fails += 100
			}
		}
		for _, id := range f.evictedRes {
			if id == resID {
				evicts++
			}
		}
		for _, call := range f.autoTriggers {
			if call.resourceID == resID {
				if call.onlyUnverified {
					autoUnverified++
				} else {
					autoAny++
				}
			}
		}
		return fails == 1 && evicts == 2 && autoUnverified == 2 && autoAny == 2
	})
}

type fakeWorkspaces struct{ egress int }

func (*fakeWorkspaces) WorkspaceDeleted(int64)                {}
func (w *fakeWorkspaces) EgressChanged(context.Context) error { w.egress++; return nil }

// 默认网桥或 tun 变更后通知运行时停下仍能直连的沙箱；与出口策略无关的网桥修改不通知。
func TestABridgePolicyChangeReachesTheSandboxes(t *testing.T) {
	bridge := func(op journal.Op, detail map[string]any) journal.Entry {
		return journal.Entry{Kind: journal.KindBridge, EntityID: "7", Op: op, Detail: detail}
	}
	for name, c := range map[string]struct {
		entry journal.Entry
		want  int
	}{
		"a default bridge is created":  {bridge(journal.OpCreated, map[string]any{"default_changed": true}), 1},
		"TUN mode is switched":         {bridge(journal.OpUpdated, map[string]any{"fields": map[string]any{"tun": map[string]any{"from": false, "to": true}}}), 1},
		"the default bridge is erased": {bridge(journal.OpDeleted, map[string]any{"default_changed": true}), 1},
		"only the remark is edited":    {bridge(journal.OpUpdated, map[string]any{"fields": map[string]any{"remark": map[string]any{"from": "", "to": "x"}}}), 0},
	} {
		w := &fakeWorkspaces{}
		for _, r := range reactions {
			if r.Name == "bridge_sandbox" && r.match(c.entry) {
				if err := r.Run(context.Background(), ReactionDeps{Workspaces: w}, journal.Committed{Entry: c.entry}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if w.egress != c.want {
			t.Errorf("%s: notified %d times, want %d", name, w.egress, c.want)
		}
	}
}
