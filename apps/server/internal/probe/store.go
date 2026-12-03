package probe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var leaseInterval = strconv.Itoa(int(nodeapi.LeaseTTL/time.Second)) + " seconds"

type store struct {
	db *sql.DB

	rulesMu  sync.Mutex
	rulesSet *rule.ProbeSet
	rulesRaw []rule.ProbeRule
	rulesGen uint64 // 规则变更递增代次, 防止并发加载写回过期缓存
}

func newStore(db *sql.DB) *store { return &store{db: db} }

const probeCols = `
	p.id, p.key, p.organization_id, p.resource_id, p.resource_kind, p.created_by_id,
	p.bridge_id, p.route, p.target_node_id, p.node_id, p.lease_expires_at, p.attempts,
	p.progress, p.result, p.error, p.started_at, p.finished_at, p.status, p.remark, p.created_at, p.updated_at,
	p.created_by_kind, p.created_by_team_id, p.created_by_label, p.requested_bridge_id, p.bridge_generation, p.cause_journal_id,
	p.claimed_at, p.resource_fingerprint, p.target_host_id, p.target_network_id`

func scanProbe(scan func(...any) error) (Probe, error) {
	var p Probe
	var routeRaw, progressRaw, resultRaw []byte
	err := scan(
		&p.ID, &p.Key, &p.OrganizationID, &p.ResourceID, &p.ResourceKind, &p.CreatedByID,
		&p.BridgeID, &routeRaw, &p.TargetNodeID, &p.NodeID, &p.LeaseExpiresAt, &p.Attempts,
		&progressRaw, &resultRaw, &p.Error, &p.StartedAt, &p.FinishedAt, &p.Status, &p.Remark, &p.CreatedAt, &p.UpdatedAt,
		&p.CreatedByKind, &p.CreatedByTeamID, &p.CreatedByLabel, &p.RequestedBridgeID, &p.BridgeGeneration, &p.CauseJournalID,
		&p.ClaimedAt, &p.resourceFingerprint, &p.TargetHostID, &p.TargetNetworkID,
	)
	if err != nil {
		return Probe{}, err
	}
	p.Route = json.RawMessage(routeJSON(routeRaw))
	if len(progressRaw) == 0 {
		p.Progress = json.RawMessage(`{}`)
	} else {
		p.Progress = progressRaw
	}
	if len(resultRaw) == 0 {
		p.Result = json.RawMessage(`{}`)
	} else {
		p.Result = resultRaw
	}
	return p, nil
}

func (s *store) Get(ctx context.Context, id int64) (Probe, error) {
	p, err := scanProbe(s.db.QueryRowContext(ctx, `
		SELECT `+probeCols+`
		FROM probes p
		WHERE p.id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}, notFoundf("probe %d not found", id)
	}
	return p, err
}

func (s *store) List(ctx context.Context, f Filter) (httpx.Page[Probe], error) {
	var w pgdb.Filter
	if f.OrganizationID > 0 {
		w.Add("p.organization_id = $%d", f.OrganizationID)
	}
	if f.ResourceID > 0 {
		w.Add("p.resource_id = $%d", f.ResourceID)
	}
	if tp := strings.ToLower(strings.TrimSpace(f.ResourceKind)); tp != "" && tp != "all" {
		w.Add("p.resource_kind = $%d", tp)
	}
	if st := strings.ToLower(strings.TrimSpace(f.Status)); st != "" && st != "all" {
		w.Add("p.status = $%d", st)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		w.Add("(p.resource_kind ILIKE $%[1]d OR p.created_by_id ILIKE $%[1]d OR p.error ILIKE $%[1]d OR p.remark ILIKE $%[1]d OR p.key ILIKE $%[1]d)", "%"+likeEscaper.Replace(q)+"%")
	}
	return pgdb.List(ctx, s.db, probeCols, "probes p", w, pgdb.Order(f.Sort, map[string]string{"created_at": "p.created_at"}, "p.id"), f.Limit, f.Offset, scanProbe)
}

func (s *store) RunningByOrganization(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT organization_id, count(*) FROM probes
		WHERE status = 'running' GROUP BY organization_id`)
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

func (s *store) ActiveCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM probes WHERE status IN ('queued', 'running')`).Scan(&n)
	return n, err
}

func (s *store) hold(ctx context.Context, nodeID, probeID int64, progress json.RawMessage) (Probe, error) {
	var pArg any
	if len(progress) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(progress, &obj); err != nil || obj == nil {
			return Probe{}, invalidf("progress must be a JSON object")
		}
		pArg = string(progress)
	}
	p, err := scanProbe(s.db.QueryRowContext(ctx, `
		UPDATE probes SET
			lease_expires_at = now() + $3::interval,
			progress = COALESCE($4::jsonb, progress)
		WHERE id = $1 AND node_id = $2 AND $2 > 0
		  AND status = 'running'
		RETURNING `+strings.ReplaceAll(probeCols, "p.", ""),
		probeID, nodeID, leaseInterval, pArg).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}, LeaseLostError{ProbeID: probeID}
	}
	return p, err
}

func (s *store) RunningByNode(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, count(*) FROM probes
		WHERE status = 'running' AND node_id IS NOT NULL GROUP BY node_id`)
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
