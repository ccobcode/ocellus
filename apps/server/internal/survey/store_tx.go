package survey

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
)

const activeStatuses = `('queued', 'running')`

type startedJob struct {
	Survey
	TaskID int64
}

func (st *store) getTx(ctx context.Context, q dbtx, id int64) (Survey, error) {
	items, err := st.querySurveysIn(ctx, q, `s.id = $1`, id)
	if err != nil {
		return Survey{}, err
	}
	if len(items) == 0 {
		return Survey{}, notFoundf("survey %d not found", id)
	}
	return items[0], nil
}

func (st *store) activeSurveysTx(ctx context.Context, q dbtx, taskID int64) ([]Survey, error) {
	return st.querySurveysIn(ctx, q, `s.status IN `+activeStatuses+`
		AND EXISTS (SELECT 1 FROM survey_node_tasks l WHERE l.survey_id = s.id AND l.node_task_id = $1)`, taskID)
}

func (st *store) createTx(ctx context.Context, tx *journal.Tx, in createRow) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO surveys (organization_id, host_id, host, port, depth, source_survey_id,
			created_by_kind, created_by_id, created_by_team_id, created_by_label, remark)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		nullID(in.OrganizationID), in.HostID, in.Host, nullPort(in.Port), max(in.Depth, 0), nullID(in.SourceSurveyID),
		in.CreatedBy.Kind, in.CreatedBy.ID, in.CreatedBy.TeamID, in.CreatedBy.Label, strings.TrimSpace(in.Remark),
	).Scan(&id)
	return id, err
}

// createDerivedTx 以主机级事务咨询锁原子校验并创建派生测绘作业；主机已有任意测绘记录时跳过并返回 false。
func (st *store) createDerivedTx(ctx context.Context, tx *journal.Tx, in createRow) (int64, bool, error) {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7919, $1::int)`, int32(in.HostID)); err != nil {
		return 0, false, err
	}
	var id int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO surveys (organization_id, host_id, host, depth, source_survey_id,
			created_by_kind, created_by_id, created_by_team_id, created_by_label, remark)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		WHERE NOT EXISTS (SELECT 1 FROM surveys WHERE host_id = $2)
		RETURNING id`,
		nullID(in.OrganizationID), in.HostID, in.Host, max(in.Depth, 0), nullID(in.SourceSurveyID),
		in.CreatedBy.Kind, in.CreatedBy.ID, in.CreatedBy.TeamID, in.CreatedBy.Label, strings.TrimSpace(in.Remark),
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

func (st *store) derivedCountTx(ctx context.Context, tx *journal.Tx, surveyID int64) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM surveys WHERE source_survey_id = $1`, surveyID).Scan(&n)
	return n, err
}

// ensureTaskTx 以单条 ON CONFLICT 语句原子复用或新建在途节点任务并关联作业；若复用的任务已在运行中则同步推进作业状态。
func (st *store) ensureTaskTx(ctx context.Context, tx *journal.Tx, networkID, organizationID int64, kind string, p nodeapi.Payload, surveyIDs []int64) (int64, bool, bool, error) {
	networkID = max(networkID, 1)
	if len(p.Ports) > 0 {
		p.Ports = slices.Compact(slices.Sorted(slices.Values(p.Ports)))
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return 0, false, false, err
	}
	var id int64
	var status string
	var created bool
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO node_tasks (network_id, key, kind, payload) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key) WHERE status IN `+activeStatuses+` DO UPDATE SET updated_at = node_tasks.updated_at
		RETURNING id, status, xmax = 0`, networkID, taskKey(networkID, organizationID, kind, p), kind, raw).Scan(&id, &status, &created); err != nil {
		return 0, false, false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO survey_node_tasks (survey_id, node_task_id) SELECT unnest($1::bigint[]), $2
		ON CONFLICT DO NOTHING`, surveyIDs, id); err != nil {
		return 0, false, false, err
	}
	running := status == StatusRunning
	if running {
		if _, err := tx.ExecContext(ctx, `
			UPDATE surveys SET status = 'running', started_at = COALESCE(started_at, now())
			WHERE status = 'queued' AND id = ANY($1)`, surveyIDs); err != nil {
			return 0, false, false, err
		}
	}
	return id, created, running, nil
}

// claimTx 以 FOR UPDATE SKIP LOCKED 领取锁定给 nodeID 或归属 networkID 的排队任务（.onion 任务选路后才可领取），并推进关联排队作业为 running。
func (st *store) claimTx(ctx context.Context, tx *journal.Tx, nodeID, networkID int64, limit int) ([]Task, []startedJob, error) {
	rows, err := tx.QueryContext(ctx, `
		UPDATE node_tasks SET status = 'running', node_id = $1, attempts = attempts + 1, claimed_at = now(),
			lease_expires_at = now() + $3::interval, started_at = COALESCE(started_at, now())
		WHERE id IN (
			SELECT t.id FROM node_tasks t
			WHERE t.status = 'queued' AND (t.assigned_node_id = $1 OR (t.assigned_node_id IS NULL AND t.network_id = $4 AND NOT `+onionTasks+`))
			ORDER BY t.id FOR UPDATE SKIP LOCKED LIMIT $2
		)
		RETURNING id`, nodeID, max(limit, 1), leaseInterval, networkID)
	if err != nil {
		return nil, nil, err
	}
	ids, err := scanIDs(rows)
	if err != nil || len(ids) == 0 {
		return []Task{}, nil, err
	}
	rows, err = tx.QueryContext(ctx, `
		UPDATE surveys s SET status = 'running', started_at = COALESCE(s.started_at, now())
		WHERE s.status = 'queued' AND s.id IN (SELECT survey_id FROM survey_node_tasks WHERE node_task_id = ANY($1))
		RETURNING s.id`, ids)
	if err != nil {
		return nil, nil, err
	}
	startedIDs, err := scanIDs(rows)
	if err != nil {
		return nil, nil, err
	}
	var started []startedJob
	if len(startedIDs) > 0 {
		jobs, err := st.querySurveysIn(ctx, tx, `s.id = ANY($1)`, startedIDs)
		if err != nil {
			return nil, nil, err
		}
		links, err := tx.QueryContext(ctx, `
			SELECT survey_id, min(node_task_id) FROM survey_node_tasks WHERE survey_id = ANY($1) AND node_task_id = ANY($2)
			GROUP BY survey_id`, startedIDs, ids)
		if err != nil {
			return nil, nil, err
		}
		taskOf := map[int64]int64{}
		for links.Next() {
			var sid, tid int64
			if err := links.Scan(&sid, &tid); err != nil {
				links.Close()
				return nil, nil, err
			}
			taskOf[sid] = tid
		}
		if err := errors.Join(links.Err(), links.Close()); err != nil {
			return nil, nil, err
		}
		for _, j := range jobs {
			started = append(started, startedJob{Survey: j, TaskID: taskOf[j.ID]})
		}
	}
	tasks, err := st.queryTasks(ctx, tx, `t.id = ANY($1) ORDER BY t.id`, ids)
	return tasks, started, err
}

// lockTaskTx 加行锁并校验节点租约归属；失配时返回 LeaseLostError。
func (st *store) lockTaskTx(ctx context.Context, tx *journal.Tx, nodeID, taskID int64) (Task, error) {
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskCols+` FROM node_tasks t WHERE t.id = $1 FOR UPDATE`, taskID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, LeaseLostError{TaskID: taskID}
	}
	if err != nil {
		return Task{}, err
	}
	if t.Status != StatusRunning || t.NodeID == nil || *t.NodeID != nodeID {
		return Task{}, LeaseLostError{TaskID: taskID}
	}
	return t, nil
}

func (st *store) renewTx(ctx context.Context, tx *journal.Tx, taskID int64, progress json.RawMessage) error {
	var p any
	if len(progress) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(progress, &obj); err != nil || obj == nil {
			return invalidf("progress must be a JSON object")
		}
		p = string(progress)
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE node_tasks t SET lease_expires_at = now() + $2::interval, progress = COALESCE($3::jsonb, t.progress) WHERE t.id = $1`,
		taskID, leaseInterval, p)
	return err
}

func (st *store) countObservationsTx(ctx context.Context, tx *journal.Tx, taskID int64, n int) error {
	if n == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE node_tasks SET result = jsonb_set(result, '{observations}', to_jsonb(COALESCE((result->>'observations')::int, 0) + $2))
		WHERE id = $1`, taskID, n)
	return err
}

func (st *store) finishTaskTx(ctx context.Context, tx *journal.Tx, taskID int64, status string, result map[string]any, errMsg string) error {
	if result == nil {
		result = map[string]any{}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE node_tasks SET status = $2, result = result || $3::jsonb, error = $4, finished_at = now(), lease_expires_at = NULL
		WHERE id = $1`, taskID, status, string(raw), errMsg)
	return err
}

func (st *store) requeueTx(ctx context.Context, tx *journal.Tx, taskID int64, errMsg string, refund bool) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE node_tasks SET status = 'queued', node_id = NULL, lease_expires_at = NULL, error = $2,
			attempts = CASE WHEN $3 THEN greatest(attempts - 1, 0) ELSE attempts END
		WHERE id = $1`, taskID, errMsg, refund)
	return err
}

// finishSurveyTx 结束作业；status 为 succeeded 时仅当全部关联任务均成功才生效。
func (st *store) finishSurveyTx(ctx context.Context, tx *journal.Tx, id int64, status, errMsg string, summary Summary) (bool, error) {
	raw, err := json.Marshal(summary)
	if err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE surveys s SET status = $2, error = $3, summary = $4, finished_at = now(), started_at = COALESCE(started_at, now())
		WHERE s.id = $1 AND s.status IN `+activeStatuses+`
		  AND ($2 = 'failed' OR NOT EXISTS (
			SELECT 1 FROM survey_node_tasks l JOIN node_tasks t ON t.id = l.node_task_id
			WHERE l.survey_id = s.id AND t.status <> 'succeeded'))`,
		id, status, errMsg, raw)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func orphanReason(reason string) string { return "no active survey needs this task: " + reason }

// endOrphansTx 终止与 surveyIDs 关联且无其余在途作业引用的节点任务。
func (st *store) endOrphansTx(ctx context.Context, tx *journal.Tx, surveyIDs []int64, reason string) ([]int64, error) {
	if len(surveyIDs) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		UPDATE node_tasks t SET status = 'failed', error = $2, lease_expires_at = NULL, finished_at = now()
		WHERE t.id IN (SELECT node_task_id FROM survey_node_tasks WHERE survey_id = ANY($1))
		  AND t.status IN `+activeStatuses+`
		  AND NOT EXISTS (SELECT 1 FROM survey_node_tasks l JOIN surveys s ON s.id = l.survey_id
			WHERE l.node_task_id = t.id AND s.status IN `+activeStatuses+`)
		RETURNING t.id`, surveyIDs, orphanReason(reason))
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

// endStrayTasksTx 兜底终止无任何在途作业关联的孤儿节点任务。
func (st *store) endStrayTasksTx(ctx context.Context, tx *journal.Tx) (int64, error) {
	res, err := tx.ExecContext(ctx, `
		UPDATE node_tasks t SET status = 'failed', error = $1, lease_expires_at = NULL, finished_at = now()
		WHERE t.status IN `+activeStatuses+`
		  AND NOT EXISTS (SELECT 1 FROM survey_node_tasks l JOIN surveys s ON s.id = l.survey_id
			WHERE l.node_task_id = t.id AND s.status IN `+activeStatuses+`)`, orphanReason("swept"))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (st *store) expireTx(ctx context.Context, tx *journal.Tx) ([]Task, int, error) {
	rows, err := tx.QueryContext(ctx, `
		UPDATE node_tasks SET
			status = CASE WHEN attempts >= $1 THEN 'failed' ELSE 'queued' END,
			error = CASE WHEN attempts >= $1 THEN $2 ELSE 'lease expired' END,
			finished_at = CASE WHEN attempts >= $1 THEN now() END,
			node_id = NULL, lease_expires_at = NULL
		WHERE status = 'running' AND lease_expires_at < now()
		RETURNING id, status = 'failed'`, MaxAttempts, fmt.Sprintf("lease expired on all %d attempts", MaxAttempts))
	if err != nil {
		return nil, 0, err
	}
	var failed []int64
	requeued := 0
	for rows.Next() {
		var id int64
		var f bool
		if err := rows.Scan(&id, &f); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if f {
			failed = append(failed, id)
		} else {
			requeued++
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(failed) == 0 {
		return nil, requeued, err
	}
	tasks, err := st.queryTasks(ctx, tx, `t.id = ANY($1) ORDER BY t.id`, failed)
	return tasks, requeued, err
}

func (st *store) activeIDs(ctx context.Context, q dbtx, organizationID int64, hostIDs []int64) ([]int64, error) {
	query := `SELECT id FROM surveys WHERE organization_id = $1 AND status IN ` + activeStatuses
	args := []any{organizationID}
	if hostIDs != nil {
		query += ` AND host_id = ANY($2)`
		args = append(args, hostIDs)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

// lockTasksTx 按 ID 升序锁定受影响的在途任务，与领取/回报保持一致的加锁顺序（先锁任务再改作业）。
func (st *store) lockTasksTx(ctx context.Context, tx *journal.Tx, surveyIDs, networkIDs []int64) error {
	_, err := tx.ExecContext(ctx, `
		SELECT t.id FROM node_tasks t
		WHERE t.status IN `+activeStatuses+`
		  AND (t.network_id = ANY($2::bigint[]) OR t.id IN (SELECT node_task_id FROM survey_node_tasks WHERE survey_id = ANY($1::bigint[])))
		ORDER BY t.id FOR UPDATE`, surveyIDs, networkIDs)
	return err
}

func (st *store) networkSurveys(ctx context.Context, q dbtx, networkIDs []int64) ([]int64, error) {
	if len(networkIDs) == 0 {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT s.id FROM surveys s
		JOIN survey_node_tasks l ON l.survey_id = s.id JOIN node_tasks t ON t.id = l.node_task_id
		WHERE t.network_id = ANY($1) AND t.status IN `+activeStatuses+` AND s.status IN `+activeStatuses+`
		ORDER BY s.id`, networkIDs)
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

func (st *store) endNetworkTasksTx(ctx context.Context, tx *journal.Tx, networkIDs []int64, reason string) error {
	if len(networkIDs) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE node_tasks SET status = 'failed', error = $2, lease_expires_at = NULL, finished_at = now()
		WHERE network_id = ANY($1) AND status IN `+activeStatuses, networkIDs, orphanReason(reason))
	return err
}

type surveyRef struct{ id, org int64 }

func surveyRefs(rows *sql.Rows, err error) ([]surveyRef, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []surveyRef
	for rows.Next() {
		var r surveyRef
		if err := rows.Scan(&r.id, &r.org); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b surveyRef) int { return cmp.Compare(a.id, b.id) })
	return out, rows.Err()
}

func (st *store) rebindHostTx(ctx context.Context, tx *journal.Tx, fromHostID, toHostID int64, toKey string) ([]surveyRef, error) {
	return surveyRefs(tx.QueryContext(ctx, `UPDATE surveys SET host_id = $2, host = $3 WHERE host_id = $1
		RETURNING id, COALESCE(organization_id, 0)`, fromHostID, toHostID, toKey))
}

func (st *store) rekeyHostTx(ctx context.Context, tx *journal.Tx, hostID int64, key string) ([]surveyRef, error) {
	return surveyRefs(tx.QueryContext(ctx, `UPDATE surveys SET host = $2 WHERE host_id = $1 AND host <> $2
		RETURNING id, COALESCE(organization_id, 0)`, hostID, key))
}

func routeColumns(r Route) (target, bridge, generation *int64, steps string) {
	if r.EntryNodeID <= 0 {
		return nil, nil, nil, "[]"
	}
	target = &r.EntryNodeID
	if r.BridgeID != nil {
		bridge, generation = r.BridgeID, &r.BridgeGeneration
	}
	steps = "[]"
	if len(r.Steps) > 0 {
		steps = string(r.Steps)
	}
	return target, bridge, generation, steps
}

func (st *store) routeNetwork(ctx context.Context, rt routeTarget, r Route) (int64, error) {
	target, bridge, gen, steps := routeColumns(r)
	res, err := st.db.ExecContext(ctx, `
		UPDATE node_tasks t SET assigned_node_id = $2, bridge_id = $3, bridge_generation = $4, route = $5::jsonb
		WHERE t.status = 'queued' AND `+routedTasks+` AND t.network_id = $1
		  AND EXISTS (SELECT 1 FROM survey_node_tasks l JOIN surveys s ON s.id = l.survey_id
			WHERE l.node_task_id = t.id AND s.organization_id = $6 AND s.status IN `+activeStatuses+`)
		  AND (t.assigned_node_id IS DISTINCT FROM $2 OR t.bridge_id IS DISTINCT FROM $3 OR t.bridge_generation IS DISTINCT FROM $4
			OR t.route <> $5::jsonb)`,
		rt.networkID, target, bridge, gen, steps, rt.organizationID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// rerouteClaimed 更新已领取任务的路线；keep 为 false 时退回队列并退还尝试次数，失租时返回 LeaseLostError。
func (st *store) rerouteClaimed(ctx context.Context, nodeID, taskID int64, r Route, keep bool) (Task, error) {
	target, bridge, gen, steps := routeColumns(r)
	t, err := scanTask(st.db.QueryRowContext(ctx, `
		UPDATE node_tasks t SET assigned_node_id = $3, bridge_id = $4, bridge_generation = $5, route = $6::jsonb,
			status = CASE WHEN $7 THEN t.status ELSE 'queued' END,
			node_id = CASE WHEN $7 THEN t.node_id END,
			lease_expires_at = CASE WHEN $7 THEN t.lease_expires_at END,
			attempts = CASE WHEN $7 THEN t.attempts ELSE greatest(t.attempts - 1, 0) END
		WHERE t.id = $1 AND t.node_id = $2 AND t.status = 'running'
		RETURNING `+taskCols, taskID, nodeID, target, bridge, gen, steps, keep).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, LeaseLostError{TaskID: taskID}
	}
	return t, err
}

func (st *store) releaseLeasesTx(ctx context.Context, tx *journal.Tx, nodeID int64, reason string) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `
		UPDATE node_tasks SET status = 'queued', node_id = NULL, lease_expires_at = NULL, error = $2,
			attempts = greatest(attempts - 1, 0)
		WHERE node_id = $1 AND status = 'running'
		RETURNING id`,
		nodeID, reason)
	if err != nil {
		return nil, err
	}
	return scanIDs(rows)
}

func scanIDs(rows *sql.Rows) ([]int64, error) {
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, errors.Join(rows.Err(), rows.Close())
}

func nullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id > 0} }

func nullPort(p int) *int {
	if p <= 0 {
		return nil
	}
	return &p
}
