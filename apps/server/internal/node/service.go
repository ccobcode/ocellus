package node

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type Networks interface {
	NetworkExists(ctx context.Context, id int64) (bool, error)
}

type Tunnels interface {
	// Disconnect 断开节点的隧道, 关掉以它为首跳的复用链.
	Disconnect(nodeID int64)
}

// Service 维护节点写操作并记全局流水 (下游路线与任务清理经领域反应执行); 联络态操作不记流水.
type Service struct {
	store    *store
	journal  *journal.Writer
	networks Networks
	tunnels  Tunnels
}

// NewService 构造节点服务 (w 与 networks 必需; tunnels 可为 nil, 如 CLI).
func NewService(db *sql.DB, w *journal.Writer, networks Networks, tunnels Tunnels) *Service {
	if w == nil || networks == nil {
		panic("node: NewService needs the journal and networks")
	}
	return &Service{store: newStore(db), journal: w, networks: networks, tunnels: tunnels}
}

func checkActor(by journal.Actor) error {
	if !by.Valid() {
		return invalidf("the node actor %q/%q is not valid", by.Kind, by.ID)
	}
	return nil
}

func (s *Service) network(ctx context.Context, id int64) (int64, error) {
	if id <= 1 {
		return 1, nil
	}
	ok, err := s.networks.NetworkExists(ctx, id)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, NotFoundError{Msg: fmt.Sprintf("network %d not found", id), Key: "network.notFound"}
	}
	return id, nil
}

func (s *Service) record(tx *journal.Tx, by journal.Actor, id int64, op journal.Op, detail map[string]any) {
	tx.Record(journal.Entry{Kind: journal.KindNode, EntityID: journal.ID(id), Op: op, Actor: by, Detail: detail})
}

// Create 新建节点并一次性返回明文令牌 (库中仅存哈希); 允许建在无主平面, 重名活跃节点返回 409.
func (s *Service) Create(ctx context.Context, by journal.Actor, name string, networkID int64) (Node, string, error) {
	if err := checkActor(by); err != nil {
		return Node{}, "", err
	}
	name = strings.TrimSpace(name)
	if !nodeNameRE.MatchString(name) {
		return Node{}, "", InvalidError{
			Msg: fmt.Sprintf("node name %q must be 1 to 64 letters, digits, '.', '_' or '-', starting with a letter or digit", name),
			Key: "node.nameInvalid",
		}
	}
	networkID, err := s.network(ctx, networkID)
	if err != nil {
		return Node{}, "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Node{}, "", err
	}
	secret := hex.EncodeToString(raw)
	var id int64
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		err := tx.QueryRowContext(ctx, `
			INSERT INTO nodes (name, network_id, token_hash) VALUES ($1, $2, $3)
			ON CONFLICT (name) WHERE status = 'active' DO NOTHING
			RETURNING id`, name, networkID, secretHash(secret)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ConflictError{Msg: fmt.Sprintf("an active node is already named %q", name), Key: "node.nameTaken"}
		}
		if err != nil {
			return err
		}
		s.record(tx, by, id, journal.OpCreated, map[string]any{"name": name, "network_id": networkID})
		return nil
	}); err != nil {
		return Node{}, "", err
	}
	n, err := s.store.Get(ctx, id)
	return n, tokenPrefix + strconv.FormatInt(id, 10) + "_" + secret, err
}

func lockTx(ctx context.Context, tx *journal.Tx, id int64) (int64, string, error) {
	var networkID int64
	var status string
	err := tx.QueryRowContext(ctx, `SELECT network_id, status FROM nodes WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&networkID, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", notFoundf("node %d not found", id)
	}
	return networkID, status, err
}

// SetNetwork 修改在用节点所属平面 (已吊销返回 409); 平面变更后由领域反应退回执行中的任务.
func (s *Service) SetNetwork(ctx context.Context, by journal.Actor, id, networkID int64) (Node, error) {
	if err := checkActor(by); err != nil {
		return Node{}, err
	}
	if networkID <= 0 {
		return Node{}, invalidf("network_id must be positive")
	}
	networkID, err := s.network(ctx, networkID)
	if err != nil {
		return Node{}, err
	}
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		from, status, err := lockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if status != Active {
			return ConflictError{Msg: fmt.Sprintf("node %d is revoked; a revoked node cannot move", id), Key: "node.revoked"}
		}
		if from == networkID {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET network_id = $2 WHERE id = $1`, id, networkID); err != nil {
			return err
		}
		s.record(tx, by, id, journal.OpUpdated, map[string]any{"network_id": map[string]any{"from": from, "to": networkID}})
		return nil
	}); err != nil {
		return Node{}, err
	}
	return s.store.Get(ctx, id)
}

// Revoke 吊销节点令牌 (幂等), 提交后立即断开反向隧道, 下游工作退回与路线重算由领域反应完成.
func (s *Service) Revoke(ctx context.Context, by journal.Actor, id int64) (Node, error) {
	if err := checkActor(by); err != nil {
		return Node{}, err
	}
	revoked := false
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		_, status, err := lockTx(ctx, tx, id)
		if err != nil || status != Active {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET status = 'revoked' WHERE id = $1`, id); err != nil {
			return err
		}
		s.record(tx, by, id, journal.OpRevoked, nil)
		revoked = true
		return nil
	}); err != nil {
		return Node{}, err
	}
	if revoked && s.tunnels != nil {
		s.tunnels.Disconnect(id)
	}
	return s.store.Get(ctx, id)
}

// Delete 软删已吊销节点 (在用节点返回 409); 历史名称保留于 Names, 引用它的网桥行由操作员自行处置.
func (s *Service) Delete(ctx context.Context, by journal.Actor, id int64) error {
	if err := checkActor(by); err != nil {
		return err
	}
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		_, status, err := lockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if status == Active {
			return ConflictError{Msg: fmt.Sprintf("node %d is active: revoke it before deleting it", id), Key: "node.revokeFirst"}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE nodes SET deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		s.record(tx, by, id, journal.OpDeleted, nil)
		return nil
	})
}

// RebindNetworkTx 在平面归并事务内迁移节点 (含软删行); 流水记 fields/merged 以区分平面变更, 保持执行中任务不退回.
func (s *Service) RebindNetworkTx(ctx context.Context, tx *journal.Tx, by journal.Actor, fromNetworkID, toNetworkID int64) (int64, error) {
	if fromNetworkID <= 1 || toNetworkID <= 1 || fromNetworkID == toNetworkID {
		return 0, nil
	}
	rows, err := tx.QueryContext(ctx, `UPDATE nodes SET network_id = $2 WHERE network_id = $1 RETURNING id, deleted_at IS NULL`, fromNetworkID, toNetworkID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var moved int64
	var live []int64
	for rows.Next() {
		var id int64
		var alive bool
		if err := rows.Scan(&id, &alive); err != nil {
			return 0, err
		}
		moved++
		if alive {
			live = append(live, id)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	slices.Sort(live)
	for _, id := range live {
		s.record(tx, by, id, journal.OpUpdated, map[string]any{"fields": []string{"network_id"}, "merged": map[string]any{"from": fromNetworkID, "to": toNetworkID}})
	}
	return moved, nil
}

// PurgeDeletedTx 在平面删除事务内校验无存活节点 (否则 409 network.hasNodes), 并物理清理已软删节点.
func (s *Service) PurgeDeletedTx(ctx context.Context, tx *journal.Tx, networkID int64) (int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name FROM nodes WHERE network_id = $1 AND deleted_at IS NULL ORDER BY id`, networkID)
	if err != nil {
		return 0, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return 0, err
		}
		names = append(names, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	if len(names) > 0 {
		return 0, ConflictError{
			Msg: fmt.Sprintf("network %d still has nodes: %s", networkID, strings.Join(names, ", ")),
			Key: "network.hasNodes",
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE network_id = $1 AND deleted_at IS NOT NULL`, networkID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type Ref struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// OnNetworksTx 与 OnNetworks 返回指定平面上的全部存活节点 (供组织删除与预览复用).
func (s *Service) OnNetworksTx(ctx context.Context, tx *journal.Tx, networkIDs []int64) ([]Ref, error) {
	return onNetworks(ctx, tx, networkIDs)
}

func (s *Service) OnNetworks(ctx context.Context, networkIDs []int64) ([]Ref, error) {
	return onNetworks(ctx, s.store.db, networkIDs)
}

func onNetworks(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, networkIDs []int64) ([]Ref, error) {
	out := []Ref{}
	if len(networkIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM nodes WHERE network_id = ANY($1) AND deleted_at IS NULL ORDER BY id`, networkIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) Authenticate(ctx context.Context, token string) (Node, error) {
	return s.store.Authenticate(ctx, token)
}

func (s *Service) See(ctx context.Context, id int64, c Contact) error { return s.store.See(ctx, id, c) }

func (s *Service) Serves(ctx context.Context, id int64, instanceID string) error {
	return s.store.Serves(ctx, id, instanceID)
}

func (s *Service) NoteVersion(ctx context.Context, id int64, version string, protocol int) error {
	return s.store.NoteVersion(ctx, id, version, protocol)
}

func (s *Service) List(ctx context.Context) ([]Node, error) { return s.store.List(ctx) }

func (s *Service) Search(ctx context.Context, f Filter) (httpx.Page[Node], error) {
	return s.store.Search(ctx, f)
}

func (s *Service) Get(ctx context.Context, id int64) (Node, error) { return s.store.Get(ctx, id) }

func (s *Service) Names(ctx context.Context) (map[int64]string, error) { return s.store.Names(ctx) }

func (s *Service) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	return s.store.GraphLinks(ctx, edge, q)
}

func (s *Service) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return s.store.GraphNodes(ctx, ids)
}
