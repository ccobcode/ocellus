package survey

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type store struct {
	db *sql.DB
}

func newStore(db *sql.DB) *store { return &store{db: db} }

var leaseInterval = strconv.Itoa(int(nodeapi.LeaseTTL/time.Second)) + " seconds"

const surveyCols = `
	s.id, COALESCE(s.organization_id, 0), s.host_id, s.host, s.port, s.depth, s.source_survey_id,
	s.created_by_kind, s.created_by_id, s.created_by_team_id, s.created_by_label, s.summary,
	s.error, s.started_at, s.finished_at, s.status, s.remark, s.created_at, s.updated_at,
	COALESCE(c.total, 0), COALESCE(c.queued, 0), COALESCE(c.running, 0), COALESCE(c.succeeded, 0), COALESCE(c.failed, 0)`

const surveyFrom = `surveys s
	LEFT JOIN LATERAL (
		SELECT count(*) AS total,
			count(*) FILTER (WHERE t.status = 'queued') AS queued,
			count(*) FILTER (WHERE t.status = 'running') AS running,
			count(*) FILTER (WHERE t.status = 'succeeded') AS succeeded,
			count(*) FILTER (WHERE t.status = 'failed') AS failed
		FROM survey_node_tasks l JOIN node_tasks t ON t.id = l.node_task_id
		WHERE l.survey_id = s.id
	) c ON true`

func scanSurvey(scan func(...any) error) (Survey, error) {
	var s Survey
	var summary []byte
	err := scan(
		&s.ID, &s.OrganizationID, &s.HostID, &s.Host, &s.Port, &s.Depth, &s.SourceSurveyID,
		&s.CreatedBy.Kind, &s.CreatedBy.ID, &s.CreatedBy.TeamID, &s.CreatedBy.Label, &summary,
		&s.Error, &s.StartedAt, &s.FinishedAt, &s.Status, &s.Remark, &s.CreatedAt, &s.UpdatedAt,
		&s.Tasks.Total, &s.Tasks.Queued, &s.Tasks.Running, &s.Tasks.Succeeded, &s.Tasks.Failed,
	)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(summary, &s.Summary)
}

func (st *store) querySurveys(ctx context.Context, where string, args ...any) ([]Survey, error) {
	return st.querySurveysIn(ctx, st.db, where, args...)
}

func (st *store) querySurveysIn(ctx context.Context, q dbtx, where string, args ...any) ([]Survey, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+surveyCols+` FROM `+surveyFrom+` WHERE `+where+` ORDER BY s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Survey{}
	for rows.Next() {
		s, err := scanSurvey(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (st *store) Get(ctx context.Context, id int64) (Survey, error) {
	items, err := st.querySurveys(ctx, `s.id = $1`, id)
	if err != nil {
		return Survey{}, err
	}
	if len(items) == 0 {
		return Survey{}, notFoundf("survey %d not found", id)
	}
	return items[0], nil
}

// Latest 返回每台主机最近一条测绘作业（organizationID > 0 时按组织过滤）。
func (st *store) Latest(ctx context.Context, organizationID int64, hostIDs []int64) (map[int64]Survey, error) {
	if len(hostIDs) == 0 {
		return map[int64]Survey{}, nil
	}
	var (
		items []Survey
		err   error
	)
	if organizationID > 0 {
		items, err = st.querySurveys(ctx, `s.id IN (
			SELECT DISTINCT ON (host_id) id FROM surveys
			WHERE organization_id = $1 AND host_id = ANY($2)
			ORDER BY host_id, id DESC)`, organizationID, hostIDs)
	} else {
		items, err = st.querySurveys(ctx, `s.id IN (
			SELECT DISTINCT ON (host_id) id FROM surveys
			WHERE host_id = ANY($1)
			ORDER BY host_id, id DESC)`, hostIDs)
	}
	if err != nil {
		return nil, err
	}
	out := make(map[int64]Survey, len(items))
	for _, s := range items {
		out[s.HostID] = s
	}
	return out, nil
}

func (st *store) List(ctx context.Context, f Filter) (httpx.Page[Survey], error) {
	var w pgdb.Filter
	if status := strings.ToLower(strings.TrimSpace(f.Status)); status != "" {
		w.Add("s.status = $%d", status)
	}
	if f.OrganizationID > 0 {
		w.Add("s.organization_id = $%d", f.OrganizationID)
	}
	w.Keywords("(s.host ILIKE $%[1]d OR s.remark ILIKE $%[1]d OR s.error ILIKE $%[1]d)", f.Query)
	return pgdb.List(ctx, st.db, surveyCols, surveyFrom, w, pgdb.Order(f.Sort, map[string]string{"created_at": "s.created_at", "finished_at": "s.finished_at NULLS LAST"}, "s.id"), f.Limit, f.Offset, scanSurvey)
}

func (st *store) RunningByOrganization(ctx context.Context) (map[int64]int64, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT organization_id, count(*) FROM surveys
		WHERE status = 'running' AND organization_id IS NOT NULL GROUP BY organization_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var org, n int64
		if err := rows.Scan(&org, &n); err != nil {
			return nil, err
		}
		out[org] = n
	}
	return out, rows.Err()
}

func (st *store) ActiveCount(ctx context.Context) (int64, error) {
	var n int64
	err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM surveys WHERE status IN ('queued', 'running')`).Scan(&n)
	return n, err
}

type createRow struct {
	OrganizationID int64
	HostID         int64
	Host           string
	Port           int
	Depth          int
	SourceSurveyID int64
	CreatedBy      CreatedBy
	Remark         string
}

func (st *store) activeSurveys(ctx context.Context, taskID int64) ([]Survey, error) {
	return st.querySurveys(ctx, `s.status IN ('queued', 'running')
		AND EXISTS (SELECT 1 FROM survey_node_tasks l WHERE l.survey_id = s.id AND l.node_task_id = $1)`, taskID)
}

// unsettled 返回全部关联任务已结束但自身仍处于在途状态的作业（供 Sweep 补结算）。
func (st *store) unsettled(ctx context.Context) ([]Survey, error) {
	return st.querySurveys(ctx, `s.status IN ('queued', 'running')
		AND c.total > 0 AND c.queued = 0 AND c.running = 0`)
}

const taskCols = `t.id, t.network_id, t.key, t.kind, t.payload, t.node_id, t.assigned_node_id, t.bridge_id, t.bridge_generation, t.route,
	t.lease_expires_at, t.claimed_at, t.attempts, t.progress, t.result, t.error, t.started_at, t.finished_at, t.status, t.created_at, t.updated_at`

const taskFrom = `node_tasks t`

func scanTask(scan func(...any) error) (Task, error) {
	var t Task
	var payload, route, progress, result []byte
	err := scan(&t.ID, &t.NetworkID, &t.Key, &t.Kind, &payload, &t.NodeID, &t.AssignedNodeID, &t.BridgeID, &t.BridgeGeneration, &route,
		&t.LeaseExpiresAt, &t.ClaimedAt, &t.Attempts, &progress, &result, &t.Error, &t.StartedAt, &t.FinishedAt, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	t.Route, t.Progress, t.Result = route, progress, result
	return t, json.Unmarshal(payload, &t.Payload)
}

func (st *store) queryTasks(ctx context.Context, q dbtx, where string, args ...any) ([]Task, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+taskCols+` FROM `+taskFrom+` WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type dbtx interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (st *store) Tasks(ctx context.Context, surveyID int64) ([]Task, error) {
	return st.queryTasks(ctx, st.db, `EXISTS (SELECT 1 FROM survey_node_tasks l WHERE l.survey_id = $1 AND l.node_task_id = t.id) ORDER BY t.id`, surveyID)
}

// taskKey 生成单飞去重键；非公网平面包含组织 ID 以隔离各组织的选路与跳板执行。
func taskKey(networkID, organizationID int64, kind string, p nodeapi.Payload) string {
	var base string
	if kind == nodeapi.KindDomain {
		if p.Port > 0 {
			base = fmt.Sprintf("domain:%s:%d", p.Domain, p.Port)
		} else {
			base = "domain:" + p.Domain
		}
	} else if len(p.Ports) > 0 {
		ports := make([]string, len(p.Ports))
		for i, n := range p.Ports {
			ports[i] = strconv.Itoa(n)
		}
		base = fmt.Sprintf("ip:%s:%s", p.IP, strings.Join(ports, ","))
	} else {
		base = "ip:" + p.IP
	}
	// 经组织网桥执行的任务不跨组织共享。
	if networkID > 1 || nodeapi.IsOnion(p.Domain) {
		return fmt.Sprintf("net:%d:org:%d:%s", networkID, organizationID, base)
	}
	return base
}

func (st *store) hold(ctx context.Context, nodeID, taskID int64, progress json.RawMessage) (Task, error) {
	var p any
	if len(progress) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(progress, &obj); err != nil || obj == nil {
			return Task{}, invalidf("progress must be a JSON object")
		}
		p = string(progress)
	}
	t, err := scanTask(st.db.QueryRowContext(ctx, `
		UPDATE node_tasks t SET lease_expires_at = now() + $3::interval, progress = COALESCE($4::jsonb, t.progress)
		WHERE t.id = $1 AND t.node_id = $2 AND t.status = 'running'
		RETURNING `+taskCols, taskID, nodeID, leaseInterval, p).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, LeaseLostError{TaskID: taskID}
	}
	return t, err
}

func (st *store) requeue(ctx context.Context, nodeID, taskID int64, errMsg string, refund bool) error {
	res, err := st.db.ExecContext(ctx, `
		UPDATE node_tasks SET status = 'queued', node_id = NULL, lease_expires_at = NULL, error = $3,
			attempts = CASE WHEN $4 THEN greatest(attempts - 1, 0) ELSE attempts END
		WHERE id = $1 AND node_id = $2 AND status = 'running'`, taskID, nodeID, errMsg, refund)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return LeaseLostError{TaskID: taskID}
	}
	return nil
}

// RebindNetworkTx 在私网归并事务内将 fromNetID 的节点任务迁移至 toNetID 并改写键前缀；同键在途任务合并关联并删除源任务。
func (st *store) RebindNetworkTx(ctx context.Context, tx *sql.Tx, fromNetID, toNetID int64) error {
	if fromNetID <= 1 || toNetID <= 1 || fromNetID == toNetID {
		return nil
	}
	from, to := fmt.Sprintf("net:%d:", fromNetID), fmt.Sprintf("net:%d:", toNetID)
	rows, err := tx.QueryContext(ctx, `
		SELECT s.id, t.id, t.status FROM node_tasks s
		JOIN node_tasks t ON t.key = $3 || substr(s.key, length($2) + 1) AND t.status IN ('queued', 'running')
		WHERE s.network_id = $1 AND s.status IN ('queued', 'running') AND starts_with(s.key, $2)`, fromNetID, from, to)
	if err != nil {
		return err
	}
	var dupFrom, dupTo, runningTo []int64
	for rows.Next() {
		var fromID, toID int64
		var status string
		if err := rows.Scan(&fromID, &toID, &status); err != nil {
			rows.Close()
			return err
		}
		dupFrom, dupTo = append(dupFrom, fromID), append(dupTo, toID)
		if status == StatusRunning {
			runningTo = append(runningTo, toID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(dupFrom) > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO survey_node_tasks (survey_id, node_task_id)
			SELECT l.survey_id, d.to_id FROM unnest($1::bigint[], $2::bigint[]) AS d(from_id, to_id)
			JOIN survey_node_tasks l ON l.node_task_id = d.from_id
			ON CONFLICT DO NOTHING`, dupFrom, dupTo); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE surveys SET status = 'running', started_at = COALESCE(started_at, now())
			WHERE status = 'queued' AND id IN (SELECT survey_id FROM survey_node_tasks WHERE node_task_id = ANY($1))`, runningTo); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM node_tasks WHERE id = ANY($1)`, dupFrom); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE node_tasks SET network_id = $2,
			key = CASE WHEN starts_with(key, $3) THEN $4 || substr(key, length($3) + 1) ELSE key END
		WHERE network_id = $1`, fromNetID, toNetID, from, to)
	return err
}

func (st *store) RunningByNode(ctx context.Context) (map[int64]int, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT node_id, count(*) FROM node_tasks WHERE status = 'running' AND node_id IS NOT NULL GROUP BY node_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

type routeTarget struct{ networkID, organizationID int64 }

// onionTasks 与 onionTask 同义；routedTasks 与 routed 同义：需要选路的任务。
const (
	onionTasks  = `(t.kind = 'domain' AND t.payload->>'domain' LIKE '%.onion')`
	routedTasks = `((t.kind = 'ip' AND t.network_id <> 1) OR ` + onionTasks + `)`
)

func (st *store) queuedRouteTargets(ctx context.Context) ([]routeTarget, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT DISTINCT t.network_id, s.organization_id FROM node_tasks t
		JOIN survey_node_tasks l ON l.node_task_id = t.id JOIN surveys s ON s.id = l.survey_id
		WHERE t.status = 'queued' AND `+routedTasks+` AND s.status IN `+activeStatuses+` AND s.organization_id IS NOT NULL
		ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []routeTarget{}
	for rows.Next() {
		var rt routeTarget
		if err := rows.Scan(&rt.networkID, &rt.organizationID); err != nil {
			return nil, err
		}
		out = append(out, rt)
	}
	return out, rows.Err()
}
