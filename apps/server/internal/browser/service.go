package browser

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var ErrBridgeInvalid = fmt.Errorf("%w: bridge", ErrInvalid)

type Organizations interface {
	Exists(ctx context.Context, id int64) (bool, error)
	MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error)
}

type BridgeRef struct {
	ID             int64
	Name           string
	OrganizationID int64
	Enabled        bool
}

type Bridges interface {
	Ref(ctx context.Context, orgID int64, ref string) (b BridgeRef, found bool, err error)
}

var sweeper = journal.System("browser.sweeper")

// Service 管理按组织隔离的浏览器会话生命周期, 接管租约, 容器热态同步与流水审计.
type Service struct {
	*core
	orgs    Organizations
	bridges Bridges
	journal *journal.Writer
}

func NewService(db *sql.DB, engine Engine, cfg Config, orgs Organizations, bridges Bridges, w *journal.Writer) *Service {
	return &Service{core: &core{store: newStore(db), pool: newPool(engine, cfg), startedAt: time.Now()}, orgs: orgs, bridges: bridges, journal: w}
}

func sessionEntry(sess Session, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: sess.OrganizationID, Kind: journal.KindBrowserSession, EntityID: journal.ID(sess.ID), Op: op, Actor: actor, Detail: detail}
}

func operatorOf(a journal.Actor) string {
	if a.Operator() {
		return a.ID
	}
	return ""
}

func bridgeRef(sess Session) string {
	if sess.BridgeID > 0 {
		return strconv.FormatInt(sess.BridgeID, 10)
	}
	return ""
}

func (s *Service) Get(ctx context.Context, orgID, sessionID int64) (Session, error) {
	if orgID <= 0 {
		return Session{}, invalidf("organization_id is required")
	}
	sess, err := s.store.Get(ctx, sessionID)
	if err != nil {
		return Session{}, err
	}
	if sess.OrganizationID != orgID {
		return Session{}, ErrNotFound
	}
	return sess, nil
}

func (s *Service) OrganizationOf(ctx context.Context, sessionID int64) (int64, error) {
	sess, err := s.store.Get(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	return sess.OrganizationID, nil
}

func (s *Service) List(ctx context.Context, f Filter) (httpx.Page[Session], error) {
	return s.store.List(ctx, f)
}

// RemoveContainer 停止并删除组织浏览器容器 (用于组织删除或网桥策略变更响应).
func (s *Service) RemoveContainer(ctx context.Context, orgID int64) { s.pool.remove(ctx, orgID) }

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

// Open 校验组织, 排除规则与指定网桥后创建会话 (同名活会话参数一致时复用, 冲突返回 ErrConflict) 并拉起容器热态.
// 热态启动失败时自动将新会话置为 closed (start_failed).
func (s *Service) Open(ctx context.Context, actor journal.Actor, orgID int64, in OpenInput) (Session, error) {
	if orgID <= 0 {
		return Session{}, invalidf("organization_id is required")
	}
	in.OrganizationID = orgID
	origin, err := NormalizeOrigin(in.Origin)
	if err != nil {
		return Session{}, err
	}
	in.Origin = origin
	ttlGiven := in.TTLSec != 0
	if in.TTLSec, err = NormalizeTTL(in.TTLSec); err != nil {
		return Session{}, err
	}
	if in.ContextOptions, err = in.ContextOptions.Normalize(); err != nil {
		return Session{}, err
	}
	in.Name, in.Bridge, in.Remark = strings.TrimSpace(in.Name), strings.TrimSpace(in.Bridge), strings.TrimSpace(in.Remark)
	ok, err := s.orgs.Exists(ctx, orgID)
	if err != nil {
		return Session{}, err
	}
	if !ok {
		return Session{}, fmt.Errorf("%w: organization %d", ErrNotFound, orgID)
	}
	if err := s.gate(ctx, orgID, in.Origin); err != nil {
		return Session{}, err
	}
	var bridgeID int64
	if in.Bridge != "" {
		b, found, err := s.bridges.Ref(ctx, orgID, in.Bridge)
		if err != nil {
			return Session{}, err
		}
		if !found {
			return Session{}, fmt.Errorf("%w: %q not found in this organization or globally", ErrBridgeInvalid, in.Bridge)
		}
		if !b.Enabled {
			return Session{}, fmt.Errorf("%w: #%d (%s) is disabled", ErrBridgeInvalid, b.ID, b.Name)
		}
		bridgeID = b.ID
	}
	if in.Name != "" {
		existing, found, err := s.store.FindLiveByName(ctx, orgID, in.Name)
		if err != nil {
			return Session{}, err
		}
		if found {
			return s.reuse(ctx, actor, existing, in, ttlGiven, bridgeID)
		}
	}
	seed, err := s.seedState(ctx, &in)
	if err != nil {
		return Session{}, err
	}
	var sess Session
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		created, err := s.store.insertTx(ctx, tx, in, bridgeID)
		if err != nil {
			return err
		}
		if hasState(seed) {
			if err := s.store.saveStateTx(ctx, tx, created.ID, seed); err != nil {
				return err
			}
		}
		sess = created
		detail := map[string]any{"origin": created.Origin}
		if created.Name != "" {
			detail["name"] = created.Name
		}
		if bridgeID > 0 {
			detail["bridge_id"] = bridgeID
		}
		if in.RestoreFromID > 0 {
			detail["restored_from"] = in.RestoreFromID
		}
		tx.Record(sessionEntry(created, journal.OpOpened, actor, detail))
		return nil
	})
	if errors.Is(err, errNameTaken) {
		existing, found, ferr := s.store.FindLiveByName(ctx, orgID, in.Name)
		if ferr != nil {
			return Session{}, ferr
		}
		if !found {
			return Session{}, conflictf("session name %q was taken and released concurrently; retry", in.Name)
		}
		return s.reuse(ctx, actor, existing, in, ttlGiven, bridgeID)
	}
	if err != nil {
		return Session{}, err
	}
	resp, err := s.ensure(ctx, sess, seed)
	if err != nil {
		bg := context.WithoutCancel(ctx)
		if cerr := s.journal.InTx(bg, func(tx *journal.Tx) error {
			closed, ok, err := s.store.closeTx(bg, tx, sess.ID)
			if err == nil && ok {
				tx.Record(sessionEntry(closed, journal.OpClosed, actor, map[string]any{"reason": "start_failed"}))
			}
			return err
		}); cerr != nil {
			slog.Warn("close a browser session that did not start failed", "session_id", sess.ID, "err", cerr)
		}
		return Session{}, err
	}
	return s.sync(ctx, actor, sess.ID, syncInput{rt: resp.runtime()}, nil)
}

func (s *Service) seedState(ctx context.Context, in *OpenInput) (json.RawMessage, error) {
	if in.RestoreFromID <= 0 {
		return nil, nil
	}
	src, err := s.Get(ctx, in.OrganizationID, in.RestoreFromID)
	if err != nil {
		return nil, err
	}
	if src.Status == StatusClosed {
		return nil, conflictf("session %d is closed and has no state to restore from", src.ID)
	}
	if in.ContextOptions.IsEmpty() {
		in.ContextOptions = src.ContextOptions
	}
	if src.Status == StatusActive {
		if st, err := s.getState(ctx, src); err == nil && hasState(st.StorageState) {
			if err := s.store.SaveState(ctx, src.ID, st.StorageState); err != nil {
				slog.Warn("save the state of a restored browser session failed", "session_id", src.ID, "err", err)
			}
			return st.StorageState, nil
		}
	}
	return s.store.LoadState(ctx, src.ID)
}

func (s *Service) reuse(ctx context.Context, actor journal.Actor, existing Session, in OpenInput, ttlGiven bool, bridgeID int64) (Session, error) {
	var diffs []string
	if in.Origin != existing.Origin {
		diffs = append(diffs, "origin "+existing.Origin)
	}
	if in.Bridge != "" && bridgeID != existing.BridgeID {
		diffs = append(diffs, "bridge "+bridgeRef(existing))
	}
	if ttlGiven && in.TTLSec != existing.TTLSec {
		diffs = append(diffs, "ttl_sec "+strconv.Itoa(existing.TTLSec))
	}
	if !in.ContextOptions.IsEmpty() && !reflect.DeepEqual(in.ContextOptions, existing.ContextOptions) {
		diffs = append(diffs, "context_options")
	}
	if in.RestoreFromID > 0 {
		diffs = append(diffs, "state (restore_from cannot apply to a live session)")
	}
	if len(diffs) > 0 {
		return Session{}, conflictf("session %q (%d) is already %s with a different %s; open it without those parameters or use another name",
			existing.Name, existing.ID, existing.Status, strings.Join(diffs, ", "))
	}
	if existing.Status == StatusActive {
		state, err := s.store.LoadState(ctx, existing.ID)
		if err != nil {
			return Session{}, err
		}
		if _, err := s.ensure(ctx, existing, state); err != nil {
			return Session{}, err
		}
		return existing, nil
	}
	return s.wake(ctx, actor, existing)
}

func (r ensureSessionResp) runtime() Runtime {
	return Runtime{CurrentURL: r.CurrentURL, ActiveTabID: r.ActiveTabID, CookieNames: r.CookieNames}
}

func (s *Service) ensure(ctx context.Context, sess Session, state json.RawMessage) (ensureSessionResp, error) {
	var opts *ContextOptions
	if !sess.ContextOptions.IsEmpty() {
		o := sess.ContextOptions
		opts = &o
	}
	var resp ensureSessionResp
	err := s.call(ctx, sess.OrganizationID, true, func(c *Client) (err error) {
		resp, err = c.EnsureSession(ctx, ensureSessionReq{
			SessionID: sess.SessionID(), Origin: sess.Origin, Bridge: bridgeRef(sess),
			ContextOptions: opts, TTLSec: sess.TTLSec, StorageState: state,
		})
		return err
	})
	return resp, err
}

// wake 确保会话在容器内持有热态: 休眠会话以条件更新翻为 active 后加载冷态, 启动失败则回退为 hibernated.
func (s *Service) wake(ctx context.Context, actor journal.Actor, sess Session) (Session, error) {
	flipped := false
	if sess.Status == StatusHibernated {
		err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
			woke, ok, err := s.store.flipTx(ctx, tx, sess.ID, setActive, StatusHibernated)
			if err != nil || !ok {
				return err
			}
			flipped, sess = true, woke
			tx.Record(sessionEntry(woke, journal.OpWoken, actor, nil))
			return nil
		})
		if err != nil {
			return Session{}, err
		}
		if !flipped {
			cur, err := s.store.Get(ctx, sess.ID)
			if err != nil {
				return Session{}, err
			}
			if cur.Status == StatusClosed {
				return Session{}, closedErr(sess.ID)
			}
			sess = cur
		}
	}
	state, err := s.store.LoadState(ctx, sess.ID)
	if err != nil {
		return Session{}, err
	}
	resp, err := s.ensure(ctx, sess, state)
	if err != nil {
		if flipped {
			bg := context.WithoutCancel(ctx)
			if herr := s.journal.InTx(bg, func(tx *journal.Tx) error {
				back, ok, err := s.store.flipTx(bg, tx, sess.ID, setHibernated, StatusActive)
				if err == nil && ok {
					tx.Record(sessionEntry(back, journal.OpHibernated, actor, map[string]any{"reason": "start_failed"}))
				}
				return err
			}); herr != nil {
				slog.Warn("hibernate a browser session that did not wake failed", "session_id", sess.ID, "err", herr)
			}
		}
		return Session{}, err
	}
	return s.sync(ctx, actor, sess.ID, syncInput{rt: resp.runtime()}, nil)
}

type syncInput struct {
	rt    Runtime
	opts  *ContextOptions
	state json.RawMessage
	touch bool
}

// sync 在单事务内落库冷态, 运行态摘要与上下文选项, 按需记录 actions 及 OpUpdated 流水.
// 若会话已关闭则仅记录 actions, 跳过冷态与元数据写入.
func (s *Service) sync(ctx context.Context, actor journal.Actor, id int64, in syncInput, actions func(cur Session, fields []string) []journal.Entry) (Session, error) {
	var out Session
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.store.getForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		out = cur
		fields := changedFields(cur, in)
		if cur.Status == StatusClosed {
			fields = nil
		}
		if actions != nil {
			for _, e := range actions(cur, fields) {
				tx.Record(e)
			}
		}
		if cur.Status == StatusClosed {
			return nil
		}
		if hasState(in.state) {
			if err := s.store.saveStateTx(ctx, tx, id, in.state); err != nil {
				return err
			}
		}
		touch := in.touch && cur.Status == StatusActive && time.Since(cur.LastActiveAt) >= touchEvery
		if len(fields) == 0 && !touch {
			return nil
		}
		if out, err = s.store.syncTx(ctx, tx, id, in.rt, in.opts, in.touch); err != nil {
			return err
		}
		if len(fields) > 0 {
			tx.Record(sessionEntry(out, journal.OpUpdated, actor, map[string]any{"fields": fields}))
		}
		return nil
	})
	return out, err
}

func changedFields(cur Session, in syncInput) []string {
	var fields []string
	if in.rt.CurrentURL != "" && in.rt.CurrentURL != cur.CurrentURL {
		fields = append(fields, "current_url")
	}
	if in.rt.CookieNames != nil && !slices.Equal(dedupStrings(in.rt.CookieNames), cur.CookieNames) {
		fields = append(fields, "cookie_names")
	}
	if in.rt.ActiveTabID != "" && in.rt.ActiveTabID != cur.ActiveTabID {
		fields = append(fields, "active_tab_id")
	}
	if in.opts != nil && !reflect.DeepEqual(*in.opts, cur.ContextOptions) {
		fields = append(fields, "context_options")
	}
	return fields
}

func (s *Service) dirtyState(ctx context.Context, sess Session, rt Runtime) (json.RawMessage, Runtime) {
	st, err := s.getState(ctx, sess)
	if err != nil || !hasState(st.StorageState) {
		return nil, rt
	}
	rt.CookieNames = st.CookieNames
	rt.CurrentURL = cmp.Or(rt.CurrentURL, st.CurrentURL)
	rt.ActiveTabID = cmp.Or(rt.ActiveTabID, st.ActiveTabID)
	return st.StorageState, rt
}

func (s *Service) requireOperable(ctx context.Context, orgID, sessionID int64) (Session, error) {
	sess, err := s.Get(ctx, orgID, sessionID)
	if err != nil {
		return Session{}, err
	}
	if sess.Status == StatusClosed {
		return Session{}, closedErr(sessionID)
	}
	return sess, nil
}

// withRehydration 调用组织容器并在热态丢失时按冷态唤醒后重试一次.
func (s *Service) withRehydration(ctx context.Context, actor journal.Actor, sess Session, fn func(*Client) error) (Session, error) {
	err := s.call(ctx, sess.OrganizationID, false, fn)
	if !errors.Is(err, errSessionNotLoaded) {
		return sess, err
	}
	woke, err := s.wake(ctx, actor, sess)
	if err != nil {
		return Session{}, err
	}
	return woke, s.call(ctx, sess.OrganizationID, true, fn)
}

func reached(err error) bool {
	return err == nil || !(errors.Is(err, ErrUnavailable) || errors.Is(err, errSessionNotLoaded) || errors.Is(err, ErrTokenRejected) || errors.Is(err, ErrBusy))
}

// Eval 在会话上执行 Playwright 脚本 (操作员接管中返回 ErrTakeover); 请求抵达容器即记录 evaluated 流水并同步变更态.
func (s *Service) Eval(ctx context.Context, actor journal.Actor, orgID, sessionID int64, in EvalInput) (EvalResult, error) {
	if strings.TrimSpace(in.Code) == "" {
		return EvalResult{}, invalidf("code is required")
	}
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return EvalResult{}, err
	}
	if err := requireController(sess, ""); err != nil {
		return EvalResult{}, err
	}
	var res EvalResult
	ran := false
	started := time.Now()
	sess, err = s.withRehydration(ctx, actor, sess, func(c *Client) (cerr error) {
		res, cerr = c.Eval(ctx, sess.SessionID(), in)
		ran = reached(cerr)
		return cerr
	})
	if !ran {
		return EvalResult{}, err
	}
	sum := sha256.Sum256([]byte(in.Code))
	evaluated := func(cur Session, _ []string) []journal.Entry {
		return []journal.Entry{sessionEntry(cur, journal.OpEvaluated, actor, map[string]any{
			"url": cmp.Or(res.FinalURL, cur.CurrentURL), "ok": err == nil,
			"duration_ms": cmp.Or(res.ElapsedMS, time.Since(started).Milliseconds()), "code_sha256": hex.EncodeToString(sum[:]),
		})}
	}
	if err != nil {
		failed := syncInput{}
		if changed, ok := errors.AsType[*contextChangedError](err); ok {
			if norm, nerr := changed.options.Normalize(); nerr == nil {
				failed.opts = &norm
			}
		}
		if _, serr := s.sync(context.WithoutCancel(ctx), actor, sessionID, failed, evaluated); serr != nil {
			slog.Warn("record a failed browser eval failed", "session_id", sessionID, "err", serr)
		}
		return EvalResult{}, err
	}
	in2 := syncInput{rt: Runtime{CurrentURL: res.FinalURL, ActiveTabID: res.TabID, CookieNames: res.CookieNames}, opts: res.UpdatedContextOptions, touch: true}
	if res.UpdatedContextOptions != nil {
		norm, nerr := res.UpdatedContextOptions.Normalize()
		if nerr != nil {
			return EvalResult{}, nerr
		}
		in2.opts = &norm
	}
	if res.StateDirty {
		in2.state, in2.rt = s.dirtyState(ctx, sess, in2.rt)
	}
	if _, err := s.sync(context.WithoutCancel(ctx), actor, sessionID, in2, evaluated); err != nil {
		return EvalResult{}, fmt.Errorf("the script ran but its session state was not saved: %w", err)
	}
	return res, nil
}

// Input 校验操作员接管租约后转发交互事件; navigate 额外校验排除规则, 并按运行态是否变化记录 navigated 或 visited 流水.
func (s *Service) Input(ctx context.Context, actor journal.Actor, orgID, sessionID int64, in TakeoverInput) (ScreenFrame, error) {
	if strings.TrimSpace(in.Kind) == "" {
		return ScreenFrame{}, invalidf("input kind is required")
	}
	operator := operatorOf(actor)
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return ScreenFrame{}, err
	}
	if err := requireLease(sess, operator); err != nil {
		return ScreenFrame{}, err
	}
	navigate := in.Kind == "navigate"
	if navigate {
		if err := s.gate(ctx, orgID, in.URL); err != nil {
			return ScreenFrame{}, err
		}
	}
	var frame ScreenFrame
	sess, err = s.withRehydration(ctx, actor, sess, func(c *Client) (err error) {
		frame, err = c.Input(ctx, sess.SessionID(), in)
		return err
	})
	if err != nil {
		return ScreenFrame{}, err
	}
	sy := syncInput{rt: Runtime{CurrentURL: frame.URL, ActiveTabID: frame.TabID, CookieNames: frame.CookieNames}, touch: true}
	if frame.StateDirty {
		sy.state, sy.rt = s.dirtyState(ctx, sess, sy.rt)
	}
	var actions func(Session, []string) []journal.Entry
	if navigate {
		actions = func(cur Session, fields []string) []journal.Entry {
			op := journal.OpVisited
			if len(fields) > 0 {
				op = journal.OpNavigated
			}
			return []journal.Entry{sessionEntry(cur, op, actor, map[string]any{"url": strings.TrimSpace(in.URL)})}
		}
	}
	if _, err := s.sync(context.WithoutCancel(ctx), actor, sessionID, sy, actions); err != nil {
		slog.Warn("update browser session metadata failed", "session_id", sessionID, "err", err)
	}
	return frame, nil
}

// Export 导出会话登录态为 Netscape cookie jar 并记录 exported 审计流水 (不含 Cookie 明文).
func (s *Service) Export(ctx context.Context, actor journal.Actor, orgID, sessionID int64, targetPath string) (ExportData, error) {
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return ExportData{}, err
	}
	var fresh json.RawMessage
	var sy syncInput
	dropped := false
	if sess.Status == StatusActive {
		st, err := s.getState(ctx, sess)
		switch {
		case errors.Is(err, errSessionNotLoaded):
			dropped = true
		case err == nil && hasState(st.StorageState):
			fresh = st.StorageState
			sy = syncInput{rt: Runtime{CurrentURL: st.CurrentURL, ActiveTabID: st.ActiveTabID, CookieNames: st.CookieNames}, state: fresh}
		}
	}
	raw := fresh
	if len(raw) == 0 {
		if raw, err = s.store.LoadState(ctx, sess.ID); err != nil {
			return ExportData{}, err
		}
	}
	var state StorageState
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &state); err != nil {
			return ExportData{}, err
		}
	}
	data := BuildExportData(sess.Origin, state)
	exported := func(cur Session, _ []string) []journal.Entry {
		return []journal.Entry{sessionEntry(cur, journal.OpExported, actor, map[string]any{"target_path": targetPath, "cookies": data.CookieCount})}
	}
	if dropped {
		err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
			back, ok, err := s.store.flipTx(ctx, tx, sess.ID, setHibernated, StatusActive)
			if err != nil {
				return err
			}
			if ok {
				tx.Record(sessionEntry(back, journal.OpHibernated, actor, map[string]any{"reason": "dropped"}))
			}
			for _, e := range exported(sess, nil) {
				tx.Record(e)
			}
			return nil
		})
	} else {
		_, err = s.sync(ctx, actor, sess.ID, sy, exported)
	}
	if err != nil {
		return ExportData{}, err
	}
	return data, nil
}

// Hibernate 取回并持久化冷态后关闭热态, 将会话置为 hibernated (须满足控制权校验, 已休眠为空操作).
func (s *Service) Hibernate(ctx context.Context, actor journal.Actor, orgID, sessionID int64) (Session, error) {
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return Session{}, err
	}
	if err := requireController(sess, operatorOf(actor)); err != nil {
		return Session{}, err
	}
	if sess.Status == StatusHibernated {
		return sess, nil
	}
	resp, err := s.closeContext(ctx, orgID, sess.SessionID(), true)
	if err != nil && !errors.Is(err, errSessionNotLoaded) && !errors.Is(err, ErrUnavailable) {
		return Session{}, err
	}
	out := sess
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.store.getForUpdate(ctx, tx, sess.ID)
		if err != nil {
			return err
		}
		out = cur
		switch cur.Status {
		case StatusClosed:
			return closedErr(sess.ID)
		case StatusHibernated:
			return nil
		}
		if hasState(resp.StorageState) {
			if err := s.store.saveStateTx(ctx, tx, sess.ID, resp.StorageState); err != nil {
				return err
			}
		}
		back, ok, err := s.store.flipTx(ctx, tx, sess.ID, setHibernated, StatusActive)
		if err != nil || !ok {
			return err
		}
		out = back
		tx.Record(sessionEntry(back, journal.OpHibernated, actor, map[string]any{"reason": "request"}))
		return nil
	})
	return out, err
}

// Close 在事务内将未关闭会话置为 closed 并删除隔离冷态, 提交后回收容器热态 (须满足控制权校验).
func (s *Service) Close(ctx context.Context, actor journal.Actor, orgID, sessionID int64) (Session, error) {
	sess, err := s.Get(ctx, orgID, sessionID)
	if err != nil {
		return Session{}, err
	}
	if sess.Status == StatusClosed {
		return sess, nil
	}
	if err := requireController(sess, operatorOf(actor)); err != nil {
		return Session{}, err
	}
	out := sess
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		closed, ok, err := s.store.closeTx(ctx, tx, sess.ID)
		if err != nil || !ok {
			return err
		}
		out = closed
		tx.Record(sessionEntry(closed, journal.OpClosed, actor, map[string]any{"reason": "request"}))
		return nil
	})
	if err != nil {
		return Session{}, err
	}
	if _, err := s.closeContext(ctx, orgID, sess.SessionID(), false); err != nil && !errors.Is(err, errSessionNotLoaded) {
		slog.Warn("close browser context failed; the sweeper reconciles it", "session_id", sess.ID, "err", err)
	}
	if out.Status != StatusClosed {
		return s.store.Get(ctx, sess.ID)
	}
	return out, nil
}

// AcquireLease 为操作员取得或续期接管租约 (必要时先唤醒会话/容器); 仅首次取得记录 taken_over, 他人持有时返回 ErrTakeover.
func (s *Service) AcquireLease(ctx context.Context, actor journal.Actor, orgID, sessionID int64) (Session, error) {
	operator := operatorOf(actor)
	if operator == "" {
		return Session{}, invalidf("operator is required")
	}
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return Session{}, err
	}
	if sess.Controller == ControllerOperator && !sess.leasedTo(operator) {
		return Session{}, takeoverErr(sess)
	}
	if sess.Status != StatusActive || !s.pool.hasContainer(orgID) {
		if sess, err = s.wake(ctx, actor, sess); err != nil {
			return Session{}, err
		}
	}
	var out Session
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.store.getForUpdate(ctx, tx, sess.ID)
		if err != nil {
			return err
		}
		switch {
		case cur.Status == StatusClosed:
			return closedErr(sess.ID)
		case cur.Status != StatusActive:
			return conflictf("session %d is %s; resume it before taking it over", sess.ID, cur.Status)
		case cur.Controller == ControllerOperator && !cur.leasedTo(operator):
			return takeoverErr(cur)
		}
		if out, err = s.store.leaseTx(ctx, tx, sess.ID, operator, LeaseTTL); err != nil {
			return err
		}
		if !cur.leasedTo(operator) {
			tx.Record(sessionEntry(out, journal.OpTakenOver, actor, map[string]any{"holder": operator}))
		}
		return nil
	})
	return out, err
}

// ReleaseLease 释放操作员的接管租约 (仅释放有效租约时记录 released; 他人持有时返回 ErrTakeover).
func (s *Service) ReleaseLease(ctx context.Context, actor journal.Actor, orgID, sessionID int64) (Session, error) {
	operator := operatorOf(actor)
	if operator == "" {
		return Session{}, invalidf("operator is required")
	}
	sess, err := s.Get(ctx, orgID, sessionID)
	if err != nil {
		return Session{}, err
	}
	out := sess
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.store.getForUpdate(ctx, tx, sess.ID)
		if err != nil {
			return err
		}
		out = cur
		if cur.Controller == ControllerOperator && !cur.leasedTo(operator) {
			return takeoverErr(cur)
		}
		released, ok, err := s.store.releaseTx(ctx, tx, sess.ID, operator)
		if err != nil || !ok {
			return err
		}
		out = released
		if cur.leasedTo(operator) {
			tx.Record(sessionEntry(released, journal.OpReleased, actor, nil))
		}
		return nil
	})
	return out, err
}

func (s *Service) dropped(ctx context.Context, actor journal.Actor, sessionID int64) {
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		back, ok, err := s.store.flipTx(ctx, tx, sessionID, setHibernated, StatusActive)
		if err == nil && ok {
			tx.Record(sessionEntry(back, journal.OpHibernated, actor, map[string]any{"reason": "dropped"}))
		}
		return err
	}); err != nil {
		slog.Warn("hibernate dropped browser session failed", "session_id", sessionID, "err", err)
	}
}

// Screen 捕获 active 会话画面帧 (仅读既有热态, 不顺延过期时间); 热态缺失时置为 hibernated (dropped).
func (s *Service) Screen(ctx context.Context, actor journal.Actor, orgID, sessionID int64, quality int, tabID string) (ScreenFrame, error) {
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return ScreenFrame{}, err
	}
	if sess.Status != StatusActive {
		return ScreenFrame{}, conflictf("session %d is %s; resume it before viewing", sessionID, sess.Status)
	}
	var frame ScreenFrame
	err = s.call(ctx, orgID, false, func(c *Client) (err error) {
		frame, err = c.Screen(ctx, sess.SessionID(), quality, tabID)
		return err
	})
	if errors.Is(err, errSessionNotLoaded) {
		s.dropped(ctx, actor, sess.ID)
		return ScreenFrame{}, notLoadedErr(sessionID)
	}
	if err != nil {
		return ScreenFrame{}, err
	}
	// 指定标签的画面只读查看, 不切换活跃标签; 运行态取标签清单里的活跃标签.
	sy := syncInput{rt: Runtime{CurrentURL: frame.URL, ActiveTabID: frame.TabID, CookieNames: frame.CookieNames}}
	for _, t := range frame.Tabs {
		if t.Active {
			sy.rt.CurrentURL, sy.rt.ActiveTabID = t.URL, t.TabID
		}
	}
	if frame.StateDirty {
		sy.state, sy.rt = s.dirtyState(ctx, sess, sy.rt)
	}
	if _, err := s.sync(ctx, actor, sess.ID, sy, nil); err != nil {
		slog.Warn("update browser session metadata failed", "session_id", sess.ID, "err", err)
	}
	return frame, nil
}

// StreamScreen 为持有接管租约的操作员打开实时画面流, 并在会话失活或失租时以结束事件收尾; 流存活期间持续占用容器引用计数.
func (s *Service) StreamScreen(ctx context.Context, actor journal.Actor, orgID, sessionID int64, quality int) (<-chan ScreenEvent, error) {
	operator := operatorOf(actor)
	sess, err := s.requireOperable(ctx, orgID, sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Status != StatusActive {
		return nil, conflictf("session %d is %s; resume it before viewing", sessionID, sess.Status)
	}
	if err := requireLease(sess, operator); err != nil {
		return nil, err
	}
	ctr, err := s.pool.acquire(ctx, orgID, false)
	if errors.Is(err, errNoContainer) {
		s.dropped(ctx, actor, sess.ID)
		return nil, notLoadedErr(sessionID)
	}
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	body, err := ctr.client.Screencast(streamCtx, sess.SessionID(), quality)
	if err != nil {
		cancel()
		ctr.recheck(ctx, err)
		s.pool.release(ctr)
		if errors.Is(err, errSessionNotLoaded) || ctr.gone.Load() {
			s.dropped(ctx, actor, sess.ID)
			return nil, notLoadedErr(sessionID)
		}
		return nil, err
	}
	var (
		mu     sync.Mutex
		reason string
	)
	stop := func(why string) {
		mu.Lock()
		if reason == "" {
			reason = why
		}
		mu.Unlock()
		cancel()
	}
	every := streamCheckEvery
	go func() {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-tick.C:
				cur, err := s.store.Get(streamCtx, sess.ID)
				switch {
				case streamCtx.Err() != nil:
					return
				case err != nil || cur.Status != StatusActive:
					stop(StreamEndInactive)
				case !cur.leasedTo(operator):
					stop(StreamEndLease)
				}
			}
		}
	}()
	events := make(chan ScreenEvent)
	emit := func(ev ScreenEvent) bool {
		select {
		case events <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	go func() {
		defer close(events)
		defer s.pool.release(ctr)
		defer body.Close()
		if relayScreencast(body, emit) {
			s.dropped(context.WithoutCancel(ctx), actor, sess.ID)
			stop(StreamEndInactive)
		} else {
			stop(StreamEndClosed)
		}
		mu.Lock()
		why := reason
		mu.Unlock()
		emit(ScreenEvent{End: why})
	}()
	return events, nil
}

// Run 执行启动对账并按 sweepEvery 周期清扫过期会话与对账容器, 直到 ctx 取消.
func (s *Service) Run(ctx context.Context) {
	s.sweepMu.Lock()
	s.reconcile(ctx, s.startedAt)
	s.sweepMu.Unlock()
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			sweepCtx, cancel := context.WithTimeout(ctx, sweepEvery*4)
			s.Sweep(sweepCtx)
			cancel()
		}
	}
}

// Sweep 在事务内休眠过期且未接管的 active 会话, 随后回收并持久化其冷态并与容器对账.
func (s *Service) Sweep(ctx context.Context) {
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	var expired []Session
	if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		got, err := querySessionsOn(ctx, tx, claimExpiredSQL)
		if err != nil {
			return err
		}
		expired = got
		for _, sess := range got {
			tx.Record(sessionEntry(sess, journal.OpHibernated, sweeper, map[string]any{"reason": "expired"}))
		}
		return nil
	}); err != nil {
		slog.Warn("claim expired browser sessions failed", "err", err)
		expired = nil
	}
	s.retireExpired(ctx, expired)
	s.reconcile(ctx, time.Now().Add(-droppedGrace))
}

func (s *Service) reconcile(ctx context.Context, idleBefore time.Time) {
	s.core.reconcile(ctx, idleBefore, func(ctx context.Context, loaded, skip []int64, idleBefore time.Time) {
		if err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
			dropped, err := querySessionsOn(ctx, tx, hibernateDroppedSQL, nonNil(loaded), nonNil(skip), idleBefore)
			for _, sess := range dropped {
				tx.Record(sessionEntry(sess, journal.OpHibernated, sweeper, map[string]any{"reason": "dropped"}))
			}
			return err
		}); err != nil {
			slog.Warn("hibernate dropped browser sessions failed", "err", err)
		}
	})
}

const (
	sweepEvery    = 15 * time.Second
	droppedGrace  = time.Minute      // 对账休眠失联热态前的空闲宽限, 避开并发拉起窗口
	touchEvery    = 10 * time.Second // 无字段变更时的过期续期节流间隔
	healthTimeout = 3 * time.Second
)

var streamCheckEvery = 2 * time.Second

type core struct {
	store *store
	pool  *pool
	// sweepMu 串行化清扫与对账, 避免对账在过期会话取回冷态前关闭其热态.
	sweepMu   sync.Mutex
	startedAt time.Time
}

func (s *core) Health(ctx context.Context) HealthStatus {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	st := HealthStatus{Containers: s.pool.count(), MaxContainers: s.pool.cfg.MaxContainers}
	if n, err := s.store.CountActive(ctx); err == nil {
		st.ActiveSessions = n
	}
	if err := s.pool.health(ctx); err != nil {
		st.Error = err.Error()
		return st
	}
	st.Available = true
	return st
}

// call 在组织容器上执行 fn; start 为 true 时按需拉起并在途中容器退出时重试一次, 否则缺失容器返回 errSessionNotLoaded.
func (s *core) call(ctx context.Context, orgID int64, start bool, fn func(*Client) error) error {
	for attempt := 0; ; attempt++ {
		c, err := s.pool.acquire(ctx, orgID, start)
		if errors.Is(err, errNoContainer) {
			return errSessionNotLoaded
		}
		if err != nil {
			return err
		}
		err = fn(c.client)
		c.recheck(ctx, err)
		s.pool.release(c)
		switch {
		case !c.gone.Load():
			return err
		case !start:
			return errSessionNotLoaded
		case attempt > 0:
			return fmt.Errorf("%w: the organization's browser container stopped", ErrUnavailable)
		}
	}
}

func (s *core) closeContext(ctx context.Context, orgID int64, handle string, returnState bool) (closeSessionResp, error) {
	var resp closeSessionResp
	err := s.call(ctx, orgID, false, func(c *Client) (err error) {
		resp, err = c.CloseSession(ctx, handle, returnState)
		return err
	})
	return resp, err
}

func (s *core) getState(ctx context.Context, sess Session) (stateResp, error) {
	var st stateResp
	err := s.call(ctx, sess.OrganizationID, false, func(c *Client) (err error) {
		st, err = c.GetState(ctx, sess.SessionID())
		return err
	})
	return st, err
}

func notLoadedErr(sessionID int64) error {
	return conflictf("session %d is no longer loaded in its browser container and is now hibernated; resume it before viewing", sessionID)
}

func relayScreencast(body io.Reader, emit func(ScreenEvent) bool) bool {
	r := bufio.NewReaderSize(body, 256<<10)
	var event string
	var data []byte
	for {
		line, err := r.ReadBytes('\n')
		line = bytes.TrimRight(line, "\r\n")
		switch {
		case len(line) == 0 && err == nil:
			switch event {
			case "frame":
				if len(data) > 0 && !emit(ScreenEvent{Frame: json.RawMessage(data)}) {
					return false
				}
			case "end":
				return true
			}
			event, data = "", nil
		case bytes.HasPrefix(line, []byte("event:")):
			event = string(bytes.TrimSpace(line[len("event:"):]))
		case bytes.HasPrefix(line, []byte("data:")):
			data = append(data, bytes.TrimPrefix(line[len("data:"):], []byte(" "))...)
		}
		if err != nil {
			return false
		}
	}
}

func (c *core) retireExpired(ctx context.Context, expired []Session) {
	for _, sess := range expired {
		resp, err := c.closeContext(ctx, sess.OrganizationID, sess.SessionID(), true)
		if err != nil {
			if !errors.Is(err, errSessionNotLoaded) {
				slog.Warn("hibernate expired browser session failed", "session_id", sess.ID, "err", err)
			}
			continue
		}
		if hasState(resp.StorageState) {
			if err := c.store.SaveState(ctx, sess.ID, resp.StorageState); err != nil {
				slog.Warn("persist expired browser session state failed", "session_id", sess.ID, "err", err)
			}
		}
	}
}

// reconcile 关闭容器内非 active 会话的孤儿热态, 并将热态丢失且空闲早于 idleBefore 的 active 会话交由 drop 置为 hibernated.
func (c *core) reconcile(ctx context.Context, idleBefore time.Time, drop func(ctx context.Context, loaded, skip []int64, idleBefore time.Time)) {
	loaded, unknown := c.pool.sweep(ctx)
	var all []int64
	for orgID, handles := range loaded {
		ids := make([]int64, 0, len(handles))
		for _, h := range handles {
			if id, err := strconv.ParseInt(h, 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
		active, err := c.store.ActiveIDs(ctx, orgID, ids)
		if err != nil {
			slog.Warn("read active browser sessions failed", "err", err)
			return
		}
		all = append(all, ids...)
		for _, h := range handles {
			if id, err := strconv.ParseInt(h, 10, 64); err == nil && active[id] {
				continue
			}
			if _, err := c.closeContext(ctx, orgID, h, false); err != nil && !errors.Is(err, errSessionNotLoaded) {
				slog.Warn("close orphan browser context failed", "organization_id", orgID, "session_id", h, "err", err)
			}
		}
	}
	skip := make([]int64, 0, len(unknown))
	for orgID := range unknown {
		skip = append(skip, orgID)
	}
	drop(ctx, all, skip, idleBefore)
}

func requireController(sess Session, operator string) error {
	if sess.Controller == ControllerOperator && !sess.leasedTo(operator) {
		return takeoverErr(sess)
	}
	return nil
}

func requireLease(sess Session, operator string) error {
	if err := requireController(sess, operator); err != nil {
		return err
	}
	if operator == "" || !sess.leasedTo(operator) {
		return conflictf("session %d: take over the session (acquire its lease) first", sess.ID)
	}
	return nil
}

func hasState(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}
