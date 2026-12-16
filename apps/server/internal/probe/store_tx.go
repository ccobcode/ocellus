package probe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

// holder 校验探针租约归属 ($2 为执行节点 ID).
const holder = `node_id = $2 AND $2 > 0`

var returningProbe = strings.ReplaceAll(probeCols, "p.", "")

func scanProbes(rows *sql.Rows, err error) ([]Probe, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Probe{}
	for rows.Next() {
		p, err := scanProbe(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func nullID(id *int64) sql.NullInt64 {
	if id == nil || *id <= 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *id, Valid: true}
}

func nullInt(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v > 0} }

type newProbe struct {
	OrganizationID int64
	ResourceID     int64
	ResourceKind   string
	Actor          journal.Actor
	Plan           RoutePlan
	RequestedID    int64
	CauseJournalID int64
	Remark         string
}

func insertProbeTx(ctx context.Context, tx *journal.Tx, in newProbe) (Probe, error) {
	raw := routeJSON(in.Plan.Route)
	var gen sql.NullInt64
	if in.Plan.BridgeID != nil {
		gen = sql.NullInt64{Int64: in.Plan.BridgeGeneration, Valid: true}
	}
	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO probes (organization_id, resource_id, resource_kind, created_by_kind, created_by_id, created_by_team_id,
			created_by_label, bridge_id, bridge_generation, requested_bridge_id, route, assigned_node_id, cause_journal_id, remark,
			target_host_id, target_network_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $14, $15, $16)
		RETURNING id`,
		in.OrganizationID, in.ResourceID, in.ResourceKind, string(in.Actor.Kind), in.Actor.ID, in.Actor.TeamID, in.Actor.Label,
		nullID(in.Plan.BridgeID), gen, nullInt(in.RequestedID), string(raw), nullID(in.Plan.EntryNodeID),
		nullInt(in.CauseJournalID), strings.TrimSpace(in.Remark), nullInt(in.Plan.TargetHostID), nullInt(in.Plan.TargetNetworkID)).Scan(&id)
	if pgdb.IsUniqueViolation(err) {
		return Probe{}, ConflictError{Msg: "a probe for this resource is already queued or running", Key: "probe.alreadyActive"}
	}
	if err != nil {
		return Probe{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE probes SET key = $2 WHERE id = $1`, id, fmt.Sprintf("probe:%d", id)); err != nil {
		return Probe{}, err
	}
	return getProbeTx(ctx, tx, id)
}

func getProbeTx(ctx context.Context, tx *journal.Tx, id int64) (Probe, error) {
	p, err := scanProbe(tx.QueryRowContext(ctx, `SELECT `+probeCols+` FROM probes p WHERE p.id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}, notFoundf("probe %d not found", id)
	}
	return p, err
}

func lockQueuedTx(ctx context.Context, tx *journal.Tx, id int64) (Probe, bool, error) {
	p, err := scanProbe(tx.QueryRowContext(ctx, `SELECT `+probeCols+` FROM probes p WHERE p.id = $1 AND p.status = 'queued' FOR UPDATE`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}, false, nil
	}
	return p, err == nil, err
}

func lockHeldTx(ctx context.Context, tx *journal.Tx, executor, id int64) (Probe, error) {
	p, err := scanProbe(tx.QueryRowContext(ctx, `
		SELECT `+probeCols+` FROM probes p WHERE p.id = $1 AND p.status = 'running' AND `+strings.ReplaceAll(holder, "node_id", "p.node_id")+`
		FOR UPDATE`, id, executor).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}, LeaseLostError{ProbeID: id}
	}
	return p, err
}

// setPlanTx 更新探针选路字段; requeue 为 true 时清空执行节点与租约, 退回队列并退还尝试次数.
func setPlanTx(ctx context.Context, tx *journal.Tx, id int64, plan RoutePlan, requeue bool, reason string) error {
	raw := routeJSON(plan.Route)
	var gen sql.NullInt64
	if plan.BridgeID != nil {
		gen = sql.NullInt64{Int64: plan.BridgeGeneration, Valid: true}
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE probes SET bridge_id = $2, bridge_generation = $3, route = $4::jsonb, assigned_node_id = $5,
			node_id = CASE WHEN $6 THEN NULL ELSE node_id END,
			status = CASE WHEN $6 THEN 'queued' ELSE status END,
			lease_expires_at = CASE WHEN $6 THEN NULL ELSE lease_expires_at END,
			attempts = CASE WHEN $6 THEN greatest(attempts - 1, 0) ELSE attempts END,
			error = CASE WHEN $7 <> '' THEN $7 ELSE error END,
			target_host_id = $8, target_network_id = $9
		WHERE id = $1`,
		id, nullID(plan.BridgeID), gen, string(raw), nullID(plan.EntryNodeID), requeue, reason, nullInt(plan.TargetHostID),
		nullInt(plan.TargetNetworkID))
	return err
}

func requeueTx(ctx context.Context, tx *journal.Tx, id int64, reason string, refund bool) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE probes SET status = 'queued', node_id = NULL, lease_expires_at = NULL, error = $2,
			attempts = CASE WHEN $3 THEN greatest(attempts - 1, 0) ELSE attempts END
		WHERE id = $1`, id, reason, refund)
	return err
}

func finishTx(ctx context.Context, tx *journal.Tx, id int64, status string, result any, reason string) error {
	if result == nil {
		result = map[string]any{}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE probes SET status = $2, result = $3::jsonb, error = $4, finished_at = now(), lease_expires_at = NULL
		WHERE id = $1`, id, status, string(raw), reason)
	return err
}

func sameRoute(p Probe, plan RoutePlan) bool {
	if !sameID(p.AssignedNodeID, plan.EntryNodeID) || !sameID(p.BridgeID, plan.BridgeID) ||
		!sameID(p.TargetHostID, &plan.TargetHostID) || !sameID(p.TargetNetworkID, &plan.TargetNetworkID) {
		return false
	}
	if p.BridgeID != nil && (p.BridgeGeneration == nil || *p.BridgeGeneration != plan.BridgeGeneration) {
		return false
	}
	return samePoints(p.Route, plan.Route)
}

func routeJSON(route json.RawMessage) string {
	if len(route) == 0 || string(route) == "null" {
		return "[]"
	}
	return string(route)
}

// samePoints 按解析后的结构比较路线 JSON, 屏蔽 jsonb 与 Go 序列化的键序差异.
func samePoints(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal([]byte(routeJSON(a)), &x) == nil && json.Unmarshal([]byte(routeJSON(b)), &y) == nil && reflect.DeepEqual(x, y)
}

func sameID(a, b *int64) bool {
	av, bv := int64(0), int64(0)
	if a != nil {
		av = *a
	}
	if b != nil {
		bv = *b
	}
	return av == bv
}

func routeDetail(bridgeID, nodeID *int64) map[string]any {
	return map[string]any{"bridge_id": bridgeID, "assigned_node_id": nodeID}
}

func ids(rows *sql.Rows, err error) ([]int64, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
