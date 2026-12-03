package router

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// 私网归并把源平面上的测绘任务带到目的平面 (删除源平面会级联删掉它们): 键前缀随之改写, 与目的平面上同键的任务合成一个;
// 之后在目的平面上完成的任务照常结算作业, 主机键已随归并改写.
func TestNetworkMergeKeepsSurveyTasks(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "Merged")
	tag := time.Now().UnixNano() / 1000 % 100000
	plane := func(slug, cidr string) asset.Network {
		var n asset.Network
		if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
			"organization_id": org.ID, "slug": fmt.Sprintf("%s-%d", slug, tag), "name": slug, "cidr": cidr,
		}, &n); code != http.StatusCreated {
			t.Fatalf("create network %s = %d", slug, code)
		}
		return n
	}
	src, dst := plane("lan", "10.77.0.0/16"), plane("corp", "10.77.0.0/16")
	register := func(networkID int64, ip string) survey.Survey {
		reg, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{
			OrganizationID: org.ID, NetworkID: networkID, RegisterItem: survey.RegisterItem{Target: ip},
		})
		if err != nil || reg.Survey == nil {
			t.Fatalf("register %s on network %d = %+v, %v", ip, networkID, reg, err)
		}
		return *reg.Survey
	}
	onlySrc := register(src.ID, "10.77.0.1")
	shared := register(src.ID, "10.77.0.2")
	sharedDst := register(dst.ID, "10.77.0.2")

	if code := e.do(t, "POST", "/api/v1/networks/merge", map[string]any{
		"source_network_id": src.ID, "target_network_id": dst.ID,
	}, nil); code != http.StatusOK {
		t.Fatalf("merge = %d", code)
	}
	taskOf := func(s survey.Survey) wiring.TaskView {
		_, tasks := e.do2Survey(t, s.ID)
		if len(tasks) != 1 {
			t.Fatalf("survey %d has tasks %+v after the merge, want one", s.ID, tasks)
		}
		return tasks[0]
	}
	moved := taskOf(onlySrc)
	if moved.NetworkID != dst.ID || moved.Key != fmt.Sprintf("net:%d:org:%d:ip:10.77.0.1", dst.ID, org.ID) || moved.Status != survey.StatusQueued {
		t.Fatalf("moved task = %+v, want it queued on network %d with the rewritten key", moved, dst.ID)
	}
	if a, b := taskOf(shared), taskOf(sharedDst); a.ID != b.ID {
		t.Fatalf("the shared host has tasks %d and %d after the merge, want the target plane's one task", a.ID, b.ID)
	}

	n, token := createNodeIn(t, e, fmt.Sprintf("corp-node-%d", tag), dst.ID)
	nc := newNodeCall(t, e, token)
	code, claimed := nc.claim(8)
	if code != http.StatusOK || len(claimed) != 2 {
		t.Fatalf("node %d on the target plane claimed %d %+v, want the two tasks", n.ID, code, claimed)
	}
	for _, task := range claimed {
		if code, _ := nc.post(taskURL(task.ID, "complete"), nodeapi.Result{}, nil); code != http.StatusOK {
			t.Fatalf("complete task %d = %d", task.ID, code)
		}
	}
	for _, s := range []survey.Survey{onlySrc, shared, sharedDst} {
		if got, _ := e.do2Survey(t, s.ID); got.Status != survey.StatusSucceeded {
			t.Fatalf("survey %d = %s (%s), want succeeded", s.ID, got.Status, got.Error)
		}
	}
}

// 任务行结束了却没有结算作业 (两次提交之间进程退出) 时, Sweep 照任务的结果结束作业, 完成事件恰好一次.
func TestSweepSettlesSurveysWhoseTasksEnded(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "Unsettled")
	tag := time.Now().UnixNano() / 1000 % 60000
	register := func(ip string) (survey.Survey, wiring.TaskView) {
		reg, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{
			OrganizationID: org.ID, RegisterItem: survey.RegisterItem{Target: ip},
		})
		if err != nil || reg.Survey == nil {
			t.Fatalf("register %s = %+v, %v", ip, reg, err)
		}
		_, tasks := e.do2Survey(t, reg.Survey.ID)
		if len(tasks) != 1 {
			t.Fatalf("survey of %s has tasks %+v, want one", ip, tasks)
		}
		return *reg.Survey, tasks[0]
	}
	done, doneTask := register(fmt.Sprintf("198.19.%d.%d", 200+tag%50, 1+tag/50%250))
	broken, brokenTask := register(fmt.Sprintf("198.19.%d.%d", 200+tag%50, 1+(tag/50+1)%250))
	if _, err := e.db.ExecContext(ctx, `UPDATE node_tasks SET status = 'succeeded', finished_at = now() WHERE id = $1`, doneTask.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE node_tasks SET status = 'failed', error = 'the scanner crashed', finished_at = now() WHERE id = $1`, brokenTask.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.svc.Surveys.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := e.do2Survey(t, done.ID); got.Status != survey.StatusSucceeded {
		t.Fatalf("survey whose task succeeded = %s (%s), want succeeded", got.Status, got.Error)
	}
	if got, _ := e.do2Survey(t, broken.ID); got.Status != survey.StatusFailed || got.Error != "the scanner crashed" {
		t.Fatalf("survey whose task failed = %s (%q), want failed with the task's error", got.Status, got.Error)
	}
	e.settle(t)
	for _, s := range []survey.Survey{done, broken} {
		got := ops(e.entries(t, org.ID, journal.KindSurvey, s.ID))
		if finished := len(slices.DeleteFunc(slices.Clone(got), func(op string) bool { return op != "finished" })); finished != 1 {
			t.Fatalf("journal of survey %d = %v, want it finished exactly once", s.ID, got)
		}
		n := 0
		for _, sig := range e.signalsOf(org.ID, "host.surveyed") {
			if sig.NodeID == fmt.Sprintf("ocellus:host:%d", s.HostID) {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("survey %d sent %d host.surveyed signals, want 1", s.ID, n)
		}
	}
}

// 私网归并合并两台各有局部平面 (local:host:<id>) 的重复主机时, 源主机局部平面上的节点, 主机与测绘任务改绑到留下的主机的局部平面,
// 不随源平面删掉, 归并也不因平面上有节点而失败. (局部平面没有组织主人.)
func TestNetworkMergeRebindsTheMergedHostsLocalPlane(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "LocalMerged")
	tag := time.Now().UnixNano() / 1000 % 100000
	plane := func(slug string) asset.Network {
		var n asset.Network
		if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
			"organization_id": org.ID, "slug": fmt.Sprintf("%s-%d", slug, tag), "name": slug, "cidr": "10.78.0.0/16",
		}, &n); code != http.StatusCreated {
			t.Fatalf("create network %s = %d", slug, code)
		}
		return n
	}
	src, dst := plane("lan"), plane("corp")
	local := func(networkID int64) (asset.Host, asset.Network) {
		h := e.member(t, org.ID, networkID, "10.78.0.5")
		n, err := e.svc.Assets.EnsureLocalPlane(ctx, admin, org.ID, h.ID)
		if err != nil {
			t.Fatal(err)
		}
		return h, n
	}
	_, srcLocal := local(src.ID)
	dstHost, dstLocal := local(dst.ID)

	n, _ := createNodeIn(t, e, fmt.Sprintf("local-node-%d", tag), srcLocal.ID)
	reg, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{
		OrganizationID: org.ID, NetworkID: srcLocal.ID, RegisterItem: survey.RegisterItem{Target: "127.0.0.1"},
	})
	if err != nil || reg.Survey == nil {
		t.Fatalf("register on the local plane = %+v, %v", reg, err)
	}

	if code := e.do(t, "POST", "/api/v1/networks/merge", map[string]any{
		"source_network_id": src.ID, "target_network_id": dst.ID,
	}, nil); code != http.StatusOK {
		t.Fatalf("merge = %d", code)
	}
	if got, err := e.svc.Nodes.Get(ctx, n.ID); err != nil || got.NetworkID != dstLocal.ID {
		t.Fatalf("node after the merge = %+v, %v; want it on %s (%d)", got, err, dstLocal.Key, dstLocal.ID)
	}
	_, tasks := e.do2Survey(t, reg.Survey.ID)
	if len(tasks) != 1 || tasks[0].NetworkID != dstLocal.ID || tasks[0].Key != fmt.Sprintf("net:%d:org:%d:ip:127.0.0.1", dstLocal.ID, org.ID) {
		t.Fatalf("survey tasks after the merge = %+v, want one on %s", tasks, dstLocal.Key)
	}
	if got, err := e.svc.Assets.LocalNetworkOfHost(ctx, dstHost.ID); err != nil || got == nil || got.ID != dstLocal.ID {
		t.Fatalf("local plane of the surviving host = %+v, %v; want %d", got, err, dstLocal.ID)
	}
}
