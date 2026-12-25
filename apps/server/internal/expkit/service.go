package expkit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
)

// maxRunTimeoutSeconds 是单次执行或试跑的超时上限。
const maxRunTimeoutSeconds = 600

var (
	ErrBridgeInvalid = fmt.Errorf("%w: bridge", ErrInvalid)
	ErrStrictPorts   = fmt.Errorf("%w: strict egress", ErrInvalid)
	ErrRuleBusy      = fmt.Errorf("%w: rule busy", ErrConflict)
	ErrIntakeClosed  = fmt.Errorf("%w: intake closed", ErrConflict)
	// ErrSnapshotChanged 表示表单快照中不存在审阅摘要对应的草稿。
	ErrSnapshotChanged = fmt.Errorf("%w: snapshot changed", ErrConflict)
)

const authorRole = "ocellus:expkit-author"

// Organizations 提供组织存在性与排除规则匹配查询。
type Organizations interface {
	Exists(ctx context.Context, id int64) (bool, error)
	MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error)
}

type BridgeRef struct {
	ID             int64
	Name           string
	OrganizationID int64
	Enabled        bool
	Strict         bool
}

// Bridges 解析本组织或全局网桥引用及组织默认网桥策略。
type Bridges interface {
	Ref(ctx context.Context, orgID int64, ref string) (b BridgeRef, found bool, err error)
	Policy(ctx context.Context, orgID int64) (hasDefault, strict bool, err error)
}

// Forms 抽象规则编写工作空间内的表单会话控制与快照读取。
type Forms interface {
	StartForm(ctx context.Context, workspaceID int64, role, input string) (int64, error)
	StopSession(ctx context.Context, sessionID int64) error
	ArchiveSession(ctx context.Context, sessionID int64) error
	FormSnapshot(ctx context.Context, sessionID int64) ([]json.RawMessage, error)
}

type Findings interface {
	InOrg(ctx context.Context, orgID, findingID int64) (bool, error)
}

type Assets interface {
	AssetsInOrg(ctx context.Context, orgID int64, ids []int64) ([]int64, error)
}

// Config 配置规则目录，回调导出地址，Docker 执行器与可选网桥中继回调。
type Config struct {
	RuntimeDir, BundledRulesDir, ExportHost, ExportDomain string
	Runner                                                Runner
	HelperBin                                             func(arch string) ([]byte, error)
	ServeBridgeConn                                       func(ctx context.Context, orgID int64, conn net.Conn)
}

type Ports struct {
	Organizations Organizations
	Bridges       Bridges
	Forms         Forms
	Findings      Findings
	Assets        Assets
}

// Service 提供 Expkit 规则执行，目录管理与录入审批写操作。
type Service struct {
	*engine
	intakes  *intakeStore
	journal  *journal.Writer
	orgs     Organizations
	bridges  Bridges
	forms    Forms
	findings Findings
	assets   Assets

	intakeMu    sync.Mutex
	intakeLocks map[int64]*sync.Mutex
}

func NewService(cfg Config, db *sql.DB, w *journal.Writer, p Ports) *Service {
	e := newEngine(cfg.RuntimeDir, cfg.BundledRulesDir, cfg.ExportHost, cfg.ExportDomain, cfg.Runner)
	if cfg.ServeBridgeConn != nil {
		e.bridge = &bridgeSupport{helperBin: cfg.HelperBin, serveConn: cfg.ServeBridgeConn}
	}
	return &Service{
		engine: e, intakes: newIntakeStore(db), journal: w,
		orgs: p.Organizations, bridges: p.Bridges, forms: p.Forms, findings: p.Findings, assets: p.Assets,
		intakeLocks: map[int64]*sync.Mutex{},
	}
}

func (s *engine) ruleLock(id string) *sync.RWMutex {
	s.ruleLocksMu.Lock()
	defer s.ruleLocksMu.Unlock()
	l, ok := s.ruleLocks[id]
	if !ok {
		l = &sync.RWMutex{}
		s.ruleLocks[id] = l
	}
	return l
}

func (s *Service) lockIntake(id int64) func() {
	s.intakeMu.Lock()
	l, ok := s.intakeLocks[id]
	if !ok {
		l = &sync.Mutex{}
		s.intakeLocks[id] = l
	}
	s.intakeMu.Unlock()
	l.Lock()
	return l.Unlock
}

func (s *Service) gate(ctx context.Context, orgID int64, target string) error {
	m, err := s.orgs.MatchExclusion(ctx, orgID, rule.ExclusionActionAll, target)
	if err != nil {
		return err
	}
	if m != nil {
		return organization.Excluded(rule.ExtractExclusionHost(target), *m)
	}
	return nil
}

func (s *Service) workspace(ctx context.Context, orgID int64) error {
	switch {
	case orgID <= 0:
		return fmt.Errorf("%w: organization is required", ErrInvalid)
	case orgID == organization.AuthorWorkspaceID:
		return fmt.Errorf("%w: rules cannot run in the rule authoring workspace", ErrInvalid)
	}
	ok, err := s.orgs.Exists(ctx, orgID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: organization %d", ErrNotFound, orgID)
	}
	return nil
}

// route 解析执行出网策略：指定网桥须属于本组织或全局且启用，留空则沿用组织默认网桥；组织默认网桥的严格隔离对指定网桥同样生效。
func (s *Service) route(ctx context.Context, orgID int64, ref string) (route, int64, error) {
	hasDefault, strict, err := s.bridges.Policy(ctx, orgID)
	if err != nil {
		return route{}, 0, fmt.Errorf("read the egress policy of organization %d: %w", orgID, err)
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return route{org: orgID, proxied: hasDefault, strict: strict}, 0, nil
	}
	b, found, err := s.bridges.Ref(ctx, orgID, ref)
	if err != nil {
		return route{}, 0, err
	}
	if !found {
		return route{}, 0, fmt.Errorf("%w: %q not found in this organization or globally", ErrBridgeInvalid, ref)
	}
	if !b.Enabled {
		return route{}, 0, fmt.Errorf("%w: #%d (%s) is disabled", ErrBridgeInvalid, b.ID, b.Name)
	}
	return route{org: orgID, ref: strconv.FormatInt(b.ID, 10), proxied: true, strict: strict || b.Strict}, b.ID, nil
}

func checkTimeout(t int) error {
	if t < 0 || t > maxRunTimeoutSeconds {
		return fmt.Errorf("%w: timeout must be between 1 and %d seconds", ErrInvalid, maxRunTimeoutSeconds)
	}
	return nil
}

// Run 在目标组织内执行已安装规则：校验排除规则与网桥，执行期持规则读锁，并在容器启动后记录 expkit_rule.ran。
func (s *Service) Run(ctx context.Context, actor journal.Actor, orgID int64, req RunRequest, onOutput func(tail string)) (RunResult, error) {
	if s.runner == nil {
		return RunResult{}, ErrNoRunner
	}
	if err := s.workspace(ctx, orgID); err != nil {
		return RunResult{}, err
	}
	if err := checkTimeout(req.Timeout); err != nil {
		return RunResult{}, err
	}
	id := strings.TrimSpace(req.RuleID)
	lock := s.ruleLock(id)
	lock.RLock()
	defer lock.RUnlock()
	cp, err := s.lookup(id)
	if err != nil {
		return RunResult{}, err
	}
	if err := s.gate(ctx, orgID, req.Target); err != nil {
		return RunResult{}, err
	}
	rt, bridgeID, err := s.route(ctx, orgID, req.Bridge)
	if err != nil {
		return RunResult{}, err
	}
	if req.Timeout == 0 {
		req.Timeout = min(cp.profile.Timeout, maxRunTimeoutSeconds)
	}
	req.OrganizationID, req.RuleID = orgID, cp.profile.ID
	res, runErr := s.runCompiled(ctx, cp, req, rt, onOutput)
	if res.Verdict != "" {
		detail := runDetail(req.Target, res, runErr)
		if bridgeID > 0 {
			detail["bridge_id"] = bridgeID
		}
		s.recordRun(ctx, journal.Entry{OrganizationID: orgID, Kind: journal.KindExpkitRule, EntityID: cp.profile.ID, Op: journal.OpRan, Actor: actor, Detail: detail})
	}
	return res, runErr
}

// DryRun 在规则编写工作空间内试跑草稿：按全局排除规则与全局默认网桥执行，并在容器启动后记录 expkit_rule.dry_ran。
func (s *Service) DryRun(ctx context.Context, actor journal.Actor, orgID int64, draft ExpkitDraft, req RunRequest, onOutput func(tail string)) (RunResult, error) {
	if s.runner == nil {
		return RunResult{}, ErrNoRunner
	}
	if orgID != organization.AuthorWorkspaceID {
		return RunResult{}, fmt.Errorf("%w: drafts dry-run only inside the rule authoring workspace", ErrInvalid)
	}
	if err := checkTimeout(req.Timeout); err != nil {
		return RunResult{}, err
	}
	if err := s.gate(ctx, 0, req.Target); err != nil {
		return RunResult{}, err
	}
	hasDefault, strict, err := s.bridges.Policy(ctx, 0)
	if err != nil {
		return RunResult{}, fmt.Errorf("read the global egress policy: %w", err)
	}
	if req.Timeout == 0 {
		cp, _, _, err := s.compileDraft(draft)
		if err != nil {
			return RunResult{}, err
		}
		req.Timeout = min(cp.profile.Timeout, maxRunTimeoutSeconds)
	}
	req.OrganizationID, req.Bridge = 0, ""
	res, runErr := s.dryRun(ctx, draft, req, route{proxied: hasDefault, strict: strict}, onOutput)
	if res.Verdict != "" {
		detail := runDetail(req.Target, res, runErr)
		if sid := actor.SessionID(); sid > 0 {
			if in, found, err := s.intakes.byFormSession(ctx, sid); err == nil && found {
				detail["intake_id"] = in.ID
			}
		}
		s.recordRun(ctx, journal.Entry{Kind: journal.KindExpkitRule, EntityID: res.RuleID, Op: journal.OpDryRan, Actor: actor, Detail: detail})
	}
	return res, runErr
}

func runDetail(target string, res RunResult, runErr error) map[string]any {
	d := map[string]any{"target": target, "verdict": res.Verdict, "duration_ms": res.DurationMS}
	if runErr != nil {
		d["error"] = runErr.Error()
	} else {
		d["exit_code"] = res.ExitCode
	}
	return d
}

// recordRun 使用取消隔离上下文落库审计，保证容器已运行后的执行记录不随调用取消丢失。
func (s *Service) recordRun(ctx context.Context, e journal.Entry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		tx.Record(e)
		return nil
	}); err != nil {
		slog.Error("record an expkit rule run failed", "rule_id", e.EntityID, "op", e.Op, "err", err)
	}
}

// DeleteRule 删除用户自定义规则（内置规则只读）：规则执行或安装中返回 ErrRuleBusy，restored 表示同名内置规则恢复生效。
func (s *Service) DeleteRule(ctx context.Context, actor journal.Actor, id string) (restored bool, err error) {
	if err := ValidateRuleID(id); err != nil {
		return false, err
	}
	lock := s.ruleLock(id)
	if !lock.TryLock() {
		return false, fmt.Errorf("%w: rule %q is running or being installed", ErrRuleBusy, id)
	}
	defer lock.Unlock()
	if restored, err = s.deleteRule(id); err != nil {
		return false, err
	}
	if err := s.journal.InTx(context.WithoutCancel(ctx), func(tx *journal.Tx) error {
		tx.Record(journal.Entry{Kind: journal.KindExpkitRule, EntityID: id, Op: journal.OpDeleted, Actor: actor, Detail: map[string]any{"restored": restored}})
		return nil
	}); err != nil {
		slog.Error("record an expkit rule deletion failed", "rule_id", id, "err", err)
	}
	return restored, nil
}

// snapshotSHA 解析表单快照条目并计算规范化 JSON 的 SHA-256 摘要。
func snapshotSHA(raw []byte) (ExpkitDraft, string, error) {
	var d ExpkitDraft
	if err := json.Unmarshal(raw, &d); err != nil {
		return ExpkitDraft{}, "", fmt.Errorf("%w: snapshot item is not a rule draft: %v", ErrInvalid, err)
	}
	b, err := json.Marshal(d)
	if err != nil {
		return ExpkitDraft{}, "", err
	}
	sum := sha256.Sum256(b)
	return d, hex.EncodeToString(sum[:]), nil
}
