// Package node 管理中心侧节点登记 (令牌, 联络, 网络平面, 吊销与删除); 测绘与探针任务队列由各自领域维护.
package node

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	Active  = "active"
	Revoked = "revoked"
)

// 节点令牌格式为 ocn_<节点ID>_<64位十六进制密钥>, 库中仅存密钥 SHA-256.
const tokenPrefix = "ocn_"

var (
	nodeNameRE = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,63}$`)
	secretRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Node 为节点模型; Online 按 nodeapi.LeaseTTL 判定, NeedsUpgrade 表示协议版本与中心不匹配.
type Node struct {
	ID              int64      `json:"id"`
	NetworkID       int64      `json:"network_id"`
	Name            string     `json:"name"`
	InstanceID      string     `json:"instance_id,omitempty"`
	InstanceName    string     `json:"instance_name,omitempty"`
	Version         string     `json:"version,omitempty"`
	Protocol        int        `json:"protocol"`
	Capacity        int        `json:"capacity"`
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at,omitempty"`
	Online          bool       `json:"online"`
	NeedsUpgrade    bool       `json:"needs_upgrade"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type Contact struct {
	InstanceID   string
	InstanceName string
	Version      string
	Protocol     int
	Capacity     int
}

type AuthError struct {
	Status int
	Msg    string
	Key    string
}

func (e AuthError) Error() string { return e.Msg }

func (e AuthError) HTTPStatus() int { return e.Status }

func (e AuthError) ErrorKey() (string, map[string]any) { return e.Key, nil }

type InvalidError struct{ Msg, Key string }

func (e InvalidError) Error() string { return e.Msg }

func (InvalidError) HTTPStatus() int { return http.StatusBadRequest }

func (e InvalidError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

type NotFoundError struct{ Msg, Key string }

func (e NotFoundError) Error() string { return e.Msg }

func (NotFoundError) HTTPStatus() int { return http.StatusNotFound }

func (e NotFoundError) ErrorKey() (string, map[string]any) { return e.Key, nil }

func notFoundf(format string, args ...any) error {
	return NotFoundError{Msg: fmt.Sprintf(format, args...)}
}

type ConflictError struct{ Msg, Key string }

func (e ConflictError) Error() string { return e.Msg }

func (ConflictError) HTTPStatus() int { return http.StatusConflict }

func (e ConflictError) ErrorKey() (string, map[string]any) { return e.Key, nil }

var errBadToken = AuthError{Status: http.StatusUnauthorized, Msg: "invalid node token", Key: "node.unauthenticated"}

func secretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

type store struct{ db *sql.DB }

func newStore(db *sql.DB) *store { return &store{db: db} }

var leaseInterval = strconv.Itoa(int(nodeapi.LeaseTTL/time.Second)) + " seconds"

const nodeCols = `n.id, n.network_id, n.name, n.instance_id, n.instance_name, n.version, n.protocol, n.capacity,
	n.last_heartbeat_at, COALESCE(n.status = 'active' AND n.last_heartbeat_at > now() - $1::interval, false),
	n.status, n.created_at, n.updated_at`

// query 中 $1 预留给 leaseInterval, where 参数从 $2 起编号.
func (st *store) query(ctx context.Context, where string, args ...any) ([]Node, error) {
	args = append([]any{leaseInterval}, args...)
	rows, err := st.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes n WHERE n.deleted_at IS NULL AND `+where+`
		ORDER BY n.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		n, err := scanNode(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func scanNode(scan func(...any) error) (Node, error) {
	var n Node
	if err := scan(&n.ID, &n.NetworkID, &n.Name, &n.InstanceID, &n.InstanceName, &n.Version, &n.Protocol, &n.Capacity,
		&n.LastHeartbeatAt, &n.Online, &n.Status, &n.CreatedAt, &n.UpdatedAt); err != nil {
		return Node{}, err
	}
	n.NeedsUpgrade = n.Protocol != 0 && n.Protocol != nodeapi.Protocol
	return n, nil
}

func (st *store) List(ctx context.Context) ([]Node, error) {
	return st.query(ctx, `true`)
}

type Filter struct {
	Query     string
	Status    string
	NetworkID int64
	IDs       []int64
	Limit     int
	Offset    int
	// Sort 为台账排序 (last_heartbeat_at, created_at, 前缀 - 倒序); 缺省新建的在前.
	Sort string
}

// searchWhere 拼装筛选条件, 参数自 $start 起编号; hits 为关键词的逐词命中条件 (排序用).
func searchWhere(f Filter, start int) (where string, args []any, hits []string, err error) {
	conds := []string{"n.deleted_at IS NULL"}
	add := func(cond string, arg any) {
		args = append(args, arg)
		conds = append(conds, fmt.Sprintf(cond, start+len(args)-1))
	}
	for _, word := range pgdb.Words(f.Query) {
		args = append(args, pgdb.Contains(word))
		hits = append(hits, fmt.Sprintf("n.name ILIKE $%d", start+len(args)-1))
	}
	if len(hits) > 0 {
		conds = append(conds, pgdb.AnyOf(hits))
	}
	switch f.Status {
	case "":
	case Active, Revoked:
		add("n.status = $%d", f.Status)
	default:
		return "", nil, nil, invalidf("node status %q is not active or revoked", f.Status)
	}
	if f.NetworkID > 0 {
		add("n.network_id = $%d", f.NetworkID)
	}
	if len(f.IDs) > 0 {
		add("n.id = ANY($%d)", f.IDs)
	}
	return strings.Join(conds, " AND "), args, hits, nil
}

// Search 分页列出节点 (默认 50, 上限由调用方限定).
func (st *store) Search(ctx context.Context, f Filter) (httpx.Page[Node], error) {
	where, args, _, err := searchWhere(f, 1)
	if err != nil {
		return httpx.Page[Node]{}, err
	}
	page := httpx.Page[Node]{Items: []Node{}}
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM nodes n WHERE `+where, args...).Scan(&page.Total); err != nil {
		return httpx.Page[Node]{}, err
	}
	// 列里的 $1 是 leaseInterval, 条件自 $2 起编号.
	where, args, hits, _ := searchWhere(f, 2)
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	order := pgdb.ByHits(hits, pgdb.Order(f.Sort, map[string]string{"last_heartbeat_at": "n.last_heartbeat_at", "created_at": "n.created_at"}, "n.id"))
	args = append([]any{leaseInterval}, args...)
	args = append(args, limit, f.Offset)
	rows, err := st.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes n WHERE `+where+`
		ORDER BY `+order+` LIMIT $`+strconv.Itoa(len(args)-1)+` OFFSET $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return httpx.Page[Node]{}, err
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNode(rows.Scan)
		if err != nil {
			return httpx.Page[Node]{}, err
		}
		page.Items = append(page.Items, n)
	}
	return page, rows.Err()
}

func (st *store) Get(ctx context.Context, id int64) (Node, error) {
	items, err := st.query(ctx, `n.id = $2`, id)
	if err != nil {
		return Node{}, err
	}
	if len(items) == 0 {
		return Node{}, notFoundf("node %d not found", id)
	}
	return items[0], nil
}

// Authenticate 校验节点令牌 (常数时间比对密钥哈希), 吊销节点返回 403.
func (st *store) Authenticate(ctx context.Context, token string) (Node, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(token), tokenPrefix)
	idText, secret, found := strings.Cut(rest, "_")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || !found || err != nil || id <= 0 || !secretRE.MatchString(secret) {
		return Node{}, errBadToken
	}
	var hash, status string
	err = st.db.QueryRowContext(ctx, `SELECT token_hash, status FROM nodes WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&hash, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, errBadToken
	}
	if err != nil {
		return Node{}, err
	}
	if subtle.ConstantTimeCompare([]byte(secretHash(secret)), []byte(hash)) != 1 {
		return Node{}, errBadToken
	}
	if status != Active {
		return Node{}, AuthError{Status: http.StatusForbidden, Msg: "the node token has been revoked", Key: "node.revoked"}
	}
	return st.Get(ctx, id)
}

// servable 约束单令牌同时仅服务一个在线实例 ($1=节点ID, $2=实例ID, $3=租期).
const servable = `id = $1 AND status = 'active' AND deleted_at IS NULL
	AND (instance_id IN ('', $2) OR last_heartbeat_at IS NULL OR last_heartbeat_at <= now() - $3::interval)`

func checkInstance(instanceID string) error {
	if instanceID == "" || len(instanceID) > 64 {
		return invalidf("instance_id must be 1 to 64 characters")
	}
	return nil
}

// See 刷新节点联络信息与心跳; 令牌已被其他在线实例占用时返回 ConflictError.
func (st *store) See(ctx context.Context, id int64, c Contact) error {
	c.InstanceID = strings.TrimSpace(c.InstanceID)
	c.InstanceName = strings.TrimSpace(c.InstanceName)
	if err := checkInstance(c.InstanceID); err != nil {
		return err
	}
	switch {
	case len(c.InstanceName) > 255 || len(c.Version) > 64:
		return invalidf("name must be at most 255 characters and the version at most 64")
	case c.Capacity < 1 || c.Capacity > nodeapi.MaxCapacity:
		return invalidf("capacity must be between 1 and %d", nodeapi.MaxCapacity)
	}
	res, err := st.db.ExecContext(ctx, `
		UPDATE nodes SET instance_id = $2, instance_name = $4, version = $5, protocol = $6, capacity = $7, last_heartbeat_at = now()
		WHERE `+servable, id, c.InstanceID, leaseInterval, c.InstanceName, c.Version, c.Protocol, c.Capacity)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	return st.unservable(ctx, id)
}

// Serves 校验令牌可服务 instanceID (规则同 See), 仅读不更新心跳.
func (st *store) Serves(ctx context.Context, id int64, instanceID string) error {
	instanceID = strings.TrimSpace(instanceID)
	if err := checkInstance(instanceID); err != nil {
		return err
	}
	var ok bool
	if err := st.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM nodes WHERE `+servable+`)`, id, instanceID, leaseInterval).Scan(&ok); err != nil {
		return err
	}
	if ok {
		return nil
	}
	return st.unservable(ctx, id)
}

func (st *store) unservable(ctx context.Context, id int64) error {
	cur, err := st.Get(ctx, id)
	if err != nil {
		return err
	}
	if cur.Status != Active {
		return AuthError{Status: http.StatusForbidden, Msg: "the node token has been revoked", Key: "node.revoked"}
	}
	return ConflictError{
		Msg: fmt.Sprintf("node %s is in use by instance %s (%s); one token serves one instance at a time", cur.Name, cur.InstanceID, cur.InstanceName),
		Key: "node.instanceConflict",
	}
}

// NoteVersion 仅记录被拒节点的版本与协议号 (不刷新心跳), 供节点页展示升级提示.
func (st *store) NoteVersion(ctx context.Context, id int64, version string, protocol int) error {
	if len(version) > 64 {
		version = version[:64]
	}
	_, err := st.db.ExecContext(ctx, `UPDATE nodes SET version = $2, protocol = $3 WHERE id = $1`, id, version, max(protocol, 0))
	return err
}

// Names 返回全部节点 (含已软删) 的 ID->名称映射, 供历史记录展示.
func (st *store) Names(ctx context.Context) (map[int64]string, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT id, name FROM nodes`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}
