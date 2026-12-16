package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// nodeClaimPoll 是长轮询重领间隔, 用于捕获租约过期回到队列的任务.
const nodeClaimPoll = 2 * time.Second

// nodeAPI 判定路径是否走节点令牌鉴权 (install.sh 免鉴权) 而跳过控制台登录鉴权.
func nodeAPI(path string) bool {
	return path == "/api/v1/nodes/install.sh" ||
		path == "/api/v1/nodes/claim" ||
		path == "/api/v1/nodes/heartbeat" ||
		path == nodeapi.ReleasePath ||
		path == nodeapi.TunnelPath ||
		strings.HasPrefix(path, "/api/v1/nodes/tasks/") ||
		strings.HasPrefix(path, "/api/v1/nodes/probes/")
}

// nodeAuth 校验节点令牌与协议版本 (不匹配返回 426 并记录节点版本), 响应头附带中心分发版本.
func nodeAuth(d Deps, h func(http.ResponseWriter, *http.Request, node.Node)) http.HandlerFunc {
	return nodeAuthWith(d, true, h)
}

// nodeAuthWith 在 protocol 为假时跳过协议版本检查 (供自动更新下载二进制).
func nodeAuthWith(d Deps, protocol bool, h func(http.ResponseWriter, *http.Request, node.Node)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n, err := d.Nodes.Authenticate(r.Context(), auth.BearerFromHeader(r.Header))
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if v := d.NodeReleases.Offered(); v != "" {
			w.Header().Set(nodeapi.ReleaseHeader, v)
		}
		if !protocol {
			h(w, r, n)
			return
		}
		sent := strings.TrimSpace(r.Header.Get(nodeapi.ProtocolHeader))
		if protocol, err := strconv.Atoi(sent); err != nil || protocol != nodeapi.Protocol {
			if err == nil {
				if err := d.Nodes.NoteVersion(r.Context(), n.ID, r.Header.Get(nodeapi.VersionHeader), protocol); err != nil {
					httpx.Internal(w, err)
					return
				}
			}
			httpx.Fail(w, http.StatusUpgradeRequired, "node.upgradeRequired",
				fmt.Sprintf("this Ocellus speaks node protocol %d and the node sent %q: run the ocellus-node of the same release", nodeapi.Protocol, sent),
				map[string]any{"protocol": nodeapi.Protocol})
			return
		}
		h(w, r, n)
	}
}

func contactOf(r *http.Request, h nodeapi.Hello) node.Contact {
	return node.Contact{
		InstanceID:   h.InstanceID,
		InstanceName: h.Name,
		Version:      strings.TrimSpace(r.Header.Get(nodeapi.VersionHeader)),
		Protocol:     nodeapi.Protocol,
		Capacity:     h.Capacity,
	}
}

func syncRules(ctx context.Context, d Deps, sentRev string) (string, []rule.Rule, error) {
	rev, list, err := d.Assets.EnabledRules(ctx)
	if err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(sentRev) == rev {
		return rev, nil, nil
	}
	return rev, list, nil
}

func syncProbeRules(ctx context.Context, d Deps, sentRev string) (string, []rule.ProbeRule, error) {
	rev, list, err := d.Probes.EnabledRules(ctx)
	if err != nil {
		return "", nil, err
	}
	if strings.TrimSpace(sentRev) == rev {
		return rev, nil, nil
	}
	return rev, list, nil
}

func claimBoth(ctx context.Context, d Deps, n node.Node, limit int, wait time.Duration) ([]survey.Task, []nodeapi.ProbeTask, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		// 每次领取前重读节点状态, 捕获长轮询期间的吊销与平面变更.
		cur, err := d.Nodes.Get(ctx, n.ID)
		if err != nil {
			return nil, nil, err
		}
		if cur.Status != node.Active {
			return []survey.Task{}, nil, nil
		}
		surveySig, probeSig := d.Surveys.WaitSignal(), d.Probes.WaitSignal()
		probes, err := d.Probes.Claim(ctx, n.ID, limit)
		if err != nil {
			return nil, nil, err
		}
		var tasks []survey.Task
		if rem := limit - len(probes); rem > 0 {
			tasks, err = d.Surveys.Claim(ctx, n.ID, cur.NetworkID, rem)
			if err != nil {
				releaseClaimed(context.WithoutCancel(ctx), d, n.ID, nil, probes)
				return nil, nil, err
			}
		}
		if len(probes) > 0 || len(tasks) > 0 || wait <= 0 {
			return tasks, probes, nil
		}
		select {
		case <-surveySig:
		case <-probeSig:
		case <-time.After(nodeClaimPoll):
		case <-deadline.C:
			return []survey.Task{}, nil, nil
		case <-ctx.Done():
			return []survey.Task{}, nil, nil
		case <-d.Closing:
			return []survey.Task{}, nil, nil
		}
	}
}

func releaseClaimed(ctx context.Context, d Deps, nodeID int64, taskIDs []int64, probes []nodeapi.ProbeTask) {
	for _, id := range taskIDs {
		if err := d.Surveys.Release(ctx, nodeID, id); err != nil {
			slog.Warn("release a claimed survey task failed", "task_id", id, "node_id", nodeID, "err", err)
		}
	}
	for _, p := range probes {
		if err := d.Probes.Release(ctx, nodeID, p.ID); err != nil {
			slog.Warn("release a claimed probe failed", "probe_id", p.ID, "node_id", nodeID, "err", err)
		}
	}
}

// wireTask 装配下发给节点的测绘任务 (平面键, 路由跳板与域名排除规则); 任一项读取失败则拒绝下发.
func wireTask(ctx context.Context, d Deps, t survey.Task, netKeys map[int64]string) (nodeapi.Task, error) {
	out := nodeapi.Task{ID: t.ID, Kind: t.Kind, Payload: t.Payload, Attempts: t.Attempts, NetworkID: max(t.NetworkID, asset.PublicNetworkID)}
	key, ok := netKeys[out.NetworkID]
	if !ok {
		n, err := d.Assets.GetNetwork(ctx, out.NetworkID)
		if err != nil {
			return out, fmt.Errorf("read the network plane: %w", err)
		}
		key = n.Key
		netKeys[out.NetworkID] = key
	}
	out.NetworkKey = key
	if t.AssignedNodeID != nil {
		// 仅使用领取期重算的原始点链 RawRoute, 已存储的 Route 经口令脱敏无法用于拨号.
		raw := t.RawRoute
		if len(raw) == 0 && len(t.Route) > 0 && string(t.Route) != "[]" {
			return out, errors.New("the route was not recomputed at the claim")
		}
		if len(raw) > 0 && string(raw) != "[]" {
			var points []bridge.Hop
			if err := json.Unmarshal(raw, &points); err != nil {
				return out, fmt.Errorf("read the route: %w", err)
			}
			hops, err := d.Bridges.AssembleRoute(ctx, *t.AssignedNodeID, points, out.NetworkID, out.NetworkKey)
			if err != nil {
				return out, fmt.Errorf("assemble the route: %w", err)
			}
			out.Hops = hops
		}
	}
	if t.Kind == nodeapi.KindDomain {
		excl, err := d.Surveys.TaskExclusions(ctx, t.ID)
		if err != nil {
			return out, fmt.Errorf("read the exclusions: %w", err)
		}
		out.Exclusions = excl
	}
	return out, nil
}

func nodeView(w http.ResponseWriter, r *http.Request, d Deps, n node.Node) (wiring.NodeView, bool) {
	views, err := d.NodeViews(r.Context(), []node.Node{n})
	if err != nil {
		httpx.Internal(w, err)
		return wiring.NodeView{}, false
	}
	return views[0], true
}

// mountNodes 挂载节点控制台接口与节点执行接口 (见 @docs/internals/node.md#节点接口).
func mountNodes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/nodes", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		f := node.Filter{Query: q.Get("q"), Status: q.Get("status"), NetworkID: q.ID("network_id"), IDs: q.IDs("ids"), Sort: q.Get("sort")}
		f.Limit, f.Offset = q.Page(50, 200)
		if q.Fail(w) {
			return
		}
		page, err := d.Nodes.Search(r.Context(), f)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		views, err := d.NodeViews(r.Context(), page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.NodeView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("POST /api/v1/nodes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name      string `json:"name"`
			NetworkID int64  `json:"network_id"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		n, token, err := d.Nodes.Create(r.Context(), operator(r), in.Name, in.NetworkID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		view, ok := nodeView(w, r, d, n)
		if !ok {
			return
		}
		httpx.Created(w, map[string]any{"node": view, "token": token})
	})

	mux.HandleFunc("PUT /api/v1/nodes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in struct {
			NetworkID int64 `json:"network_id"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		n, err := d.Nodes.SetNetwork(r.Context(), operator(r), id, in.NetworkID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if view, ok := nodeView(w, r, d, n); ok {
			httpx.OK(w, view)
		}
	})

	mux.HandleFunc("POST /api/v1/nodes/{id}/revoke", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		n, err := d.Nodes.Revoke(r.Context(), operator(r), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if view, ok := nodeView(w, r, d, n); ok {
			httpx.OK(w, view)
		}
	})

	mux.HandleFunc("DELETE /api/v1/nodes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Nodes.Delete(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	// ---- 节点接口 ----

	mux.HandleFunc("GET /api/v1/nodes/install.sh", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		_, _ = w.Write(node.InstallScript)
	})

	mux.HandleFunc("GET "+nodeapi.ReleasePath, nodeAuthWith(d, false, func(w http.ResponseWriter, r *http.Request, _ node.Node) {
		q := httpx.Query(r)
		f, sum, err := d.NodeReleases.Open(q.Get("os"), q.Get("arch"))
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		defer func() { _ = f.Close() }()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set(nodeapi.ReleaseSHA256Header, sum)
		http.ServeContent(w, r, "", time.Time{}, f)
	}))

	// 反向隧道按单令牌单实例互斥: 另一在线实例以 409 拒绝.
	mux.HandleFunc("GET "+nodeapi.TunnelPath, nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		if err := d.Nodes.Serves(r.Context(), n.ID, r.Header.Get(nodeapi.InstanceHeader)); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			slog.Warn("accept node reverse tunnel websocket failed", "node_id", n.ID, "err", err)
			return
		}
		tc, err := dialer.NewTunnelClient(websocket.NetConn(r.Context(), ws, websocket.MessageBinary))
		if err != nil {
			_ = ws.CloseNow()
			slog.Warn("init node reverse tunnel mux failed", "node_id", n.ID, "err", err)
			return
		}
		defer d.Bridges.Hub().Register(n.ID, tc)()
		slog.Info("node reverse tunnel registered", "node_id", n.ID, "name", n.Name)
		tc.Wait()
		slog.Info("node reverse tunnel disconnected", "node_id", n.ID, "name", n.Name)
	}))

	mux.HandleFunc("POST /api/v1/nodes/claim", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		var in nodeapi.ClaimRequest
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if in.Free < 1 {
			httpx.Fail(w, http.StatusBadRequest, "", "free must be at least 1", nil)
			return
		}
		if err := d.Nodes.See(r.Context(), n.ID, contactOf(r, in.Hello)); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		tasks, probes, err := claimBoth(r.Context(), d, n, min(in.Free, nodeapi.MaxCapacity), nodeapi.ClaimWait)
		if err != nil {
			if r.Context().Err() == nil {
				ownStatus.Fail(w, err)
			}
			return
		}
		taskIDs := make([]int64, len(tasks))
		for i, t := range tasks {
			taskIDs[i] = t.ID
		}
		rev, rules, err := syncRules(r.Context(), d, in.RuleRevision)
		var prev string
		var prules []rule.ProbeRule
		if err == nil {
			prev, prules, err = syncProbeRules(r.Context(), d, in.ProbeRuleRevision)
		}
		if err != nil {
			releaseClaimed(context.WithoutCancel(r.Context()), d, n.ID, taskIDs, probes)
			if r.Context().Err() == nil {
				httpx.Internal(w, err)
			}
			return
		}
		out := nodeapi.Claim{
			Tasks:             make([]nodeapi.Task, 0, len(tasks)),
			Probes:            probes,
			RuleRevision:      rev,
			Rules:             rules,
			ProbeRuleRevision: prev,
			ProbeRules:        prules,
		}
		netKeys := map[int64]string{asset.PublicNetworkID: asset.PublicNetworkKey}
		held := make([]int64, 0, len(tasks))
		for _, t := range tasks {
			wt, err := wireTask(r.Context(), d, t, netKeys)
			if err != nil && r.Context().Err() == nil {
				// 装配失败 (跳板缺失或排除规则不可读) 时拒绝下发并计一次失败.
				slog.Warn("assemble a survey task for the node", "task_id", t.ID, "node_id", n.ID, "err", err)
				if err := d.Surveys.Fail(r.Context(), n.ID, t.ID, err.Error()); err != nil {
					slog.Warn("fail an unassembled survey task failed", "task_id", t.ID, "node_id", n.ID, "err", err)
				}
				continue
			}
			held = append(held, t.ID)
			if err == nil {
				out.Tasks = append(out.Tasks, wt)
			}
		}
		if r.Context().Err() != nil {
			releaseClaimed(context.WithoutCancel(r.Context()), d, n.ID, held, probes)
			return
		}
		httpx.OK(w, out)
	}))

	mux.HandleFunc("POST /api/v1/nodes/heartbeat", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		var in nodeapi.HeartbeatRequest
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Nodes.See(r.Context(), n.ID, contactOf(r, in.Hello)); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		rev, rules, err := syncRules(r.Context(), d, in.RuleRevision)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		prev, prules, err := syncProbeRules(r.Context(), d, in.ProbeRuleRevision)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		out := nodeapi.Heartbeat{
			Lost:              []int64{},
			LostProbes:        []int64{},
			RuleRevision:      rev,
			Rules:             rules,
			ProbeRuleRevision: prev,
			ProbeRules:        prules,
		}
		for _, p := range in.Tasks {
			_, err := d.Surveys.Renew(r.Context(), n.ID, p.ID, p.Progress)
			switch {
			case err == nil:
			case errors.As(err, new(survey.LeaseLostError)):
				out.Lost = append(out.Lost, p.ID)
			default:
				ownStatus.Fail(w, err)
				return
			}
		}
		for _, p := range in.Probes {
			_, err := d.Probes.Renew(r.Context(), n.ID, p.ID, p.Progress)
			switch {
			case err == nil:
			case errors.As(err, new(probe.LeaseLostError)):
				out.LostProbes = append(out.LostProbes, p.ID)
			default:
				ownStatus.Fail(w, err)
				return
			}
		}
		httpx.OK(w, out)
	}))

	mux.HandleFunc("POST /api/v1/nodes/tasks/{id}/batches", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in nodeapi.Batch
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Surveys.Ingest(r.Context(), n.ID, id, in); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))

	mux.HandleFunc("POST /api/v1/nodes/tasks/{id}/complete", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in nodeapi.Result
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Surveys.Complete(r.Context(), n.ID, id, in); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))

	mux.HandleFunc("POST /api/v1/nodes/tasks/{id}/fail", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in nodeapi.Failure
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Surveys.Fail(r.Context(), n.ID, id, in.Reason); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))

	mux.HandleFunc("POST /api/v1/nodes/tasks/{id}/release", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in struct{}
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Surveys.Release(r.Context(), n.ID, id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))

	mux.HandleFunc("POST /api/v1/nodes/probes/{id}/complete", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in nodeapi.ProbeResult
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Probes.Complete(r.Context(), n.ID, id, in); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))

	mux.HandleFunc("POST /api/v1/nodes/probes/{id}/fail", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in nodeapi.Failure
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Probes.Fail(r.Context(), n.ID, id, in.Reason); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))

	mux.HandleFunc("POST /api/v1/nodes/probes/{id}/release", nodeAuth(d, func(w http.ResponseWriter, r *http.Request, n node.Node) {
		id, ok := httpx.PathID(w, r, "id")
		var in struct{}
		if !ok || !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Probes.Release(r.Context(), n.ID, id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
	}))
}
