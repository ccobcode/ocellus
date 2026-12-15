package asset

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/rule"
)

type Exclusions interface {
	MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error)
	// MatchExclusionTx 同 MatchExclusion, 缓存未命中时在调用方事务内读库.
	MatchExclusionTx(ctx context.Context, tx *journal.Tx, orgID int64, action, target string) (*rule.Exclusion, error)
}

type Organizations interface {
	Exists(ctx context.Context, id int64) (bool, error)
}

// MergeMap 记录平面归并的源到目标 ID 映射 (含嵌套局部平面) 及 ID 不变但 key 变更的主机列表.
type MergeMap struct {
	Networks map[int64]int64
	Hosts    map[int64]int64
	Assets   map[int64]int64
	Rekeyed  []int64
}

// MergeParticipant 在平面归并事务中改写对源平面, 主机与资产的引用并记录流水, 执行时机在源行删除之前.
type MergeParticipant interface {
	RebindTx(ctx context.Context, tx *journal.Tx, m MergeMap, by journal.Actor) error
}

// HostLeavingParticipant 在主机移出组织的事务中终止针对这些主机的在途任务.
type HostLeavingParticipant interface {
	HostsLeavingTx(ctx context.Context, tx *journal.Tx, orgID int64, hostIDs []int64, by journal.Actor) error
}

// AssetDeletionParticipant 在资产删除事务中清理对已删资产 ID 的引用.
type AssetDeletionParticipant interface {
	AssetsDeletedTx(ctx context.Context, tx *journal.Tx, assetIDs []int64, by journal.Actor) error
}

// NetworkDeletionParticipant 在平面删除事务中校验并清理引用; 存在存活引用时返回 409 (network.hasNodes).
type NetworkDeletionParticipant interface {
	NetworkDeletingTx(ctx context.Context, tx *journal.Tx, networkID int64, by journal.Actor) error
}

// Forms 抽象规则编写工作空间的表单会话能力, FormSnapshot 返回会话经 FormAdd 提交的条目.
type Forms interface {
	StartForm(ctx context.Context, workspaceID int64, role, input string) (int64, error)
	StopSession(ctx context.Context, id int64) error
	ArchiveSession(ctx context.Context, id int64) error
	FormSnapshot(ctx context.Context, sessionID int64) ([]json.RawMessage, error)
}

type Ports struct {
	Exclusions      Exclusions
	Organizations   Organizations
	Merge           []MergeParticipant
	HostLeaving     []HostLeavingParticipant
	AssetDeletion   []AssetDeletionParticipant
	NetworkDeletion []NetworkDeletionParticipant
	Forms           Forms
	// CDN 为新登记的 IP 主机打 CDN 标记, 为 nil 时使用内置网段 CheckCDN.
	CDN func(netip.Addr) (kind, provider string)
}

// Service 是主机与资产库的读写入口. 写操作在事务内更新表, 调用参与方并记流水, 无状态变化时跳过流水; 主机入组织统一经 Admit / AdmitTx.
type Service struct {
	store   *store
	journal *journal.Writer
	ports   Ports

	intakeMu    sync.Mutex
	intakeLocks map[int64]*sync.Mutex
}

func NewService(db *sql.DB, w *journal.Writer, ports Ports) *Service {
	st := newStore(db)
	if ports.CDN != nil {
		st.CDN = ports.CDN
	}
	return &Service{store: st, journal: w, ports: ports, intakeLocks: map[int64]*sync.Mutex{}}
}

// lockIntake 按录入 ID 在进程内串行化审批动作.
func (s *Service) lockIntake(id int64) func() {
	s.intakeMu.Lock()
	mu := s.intakeLocks[id]
	if mu == nil {
		mu = &sync.Mutex{}
		s.intakeLocks[id] = mu
	}
	s.intakeMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func foreignKeyViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == constraint
}

func organizationNotFound(id int64) error {
	return NotFoundError{Msg: "organization not found", Key: "organization.notFound", Args: map[string]any{"id": id}}
}

func entry(org int64, kind journal.Kind, id int64, op journal.Op, by journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: org, Kind: kind, EntityID: journal.ID(id), Op: op, Actor: by, Detail: detail}
}
