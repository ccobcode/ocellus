package expkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

type fakeOrgs struct {
	exists   map[int64]bool
	excluded map[int64]string // 组织 -> 命中的主机名
}

func (f *fakeOrgs) Exists(_ context.Context, id int64) (bool, error) { return f.exists[id], nil }

func (f *fakeOrgs) MatchExclusion(_ context.Context, orgID int64, _, target string) (*rule.Exclusion, error) {
	if host, ok := f.excluded[orgID]; ok && rule.ExtractExclusionHost(target) == host {
		return &rule.Exclusion{Kind: rule.ExclusionKindDomain, Pattern: host, Reason: "out of scope"}, nil
	}
	return nil, nil
}

type fakeBridges struct {
	refs            map[string]BridgeRef
	hasDefault, tun bool
	policyErr       error
}

func (f *fakeBridges) Ref(_ context.Context, _ int64, ref string) (BridgeRef, bool, error) {
	b, ok := f.refs[ref]
	return b, ok, nil
}

func (f *fakeBridges) Policy(context.Context, int64) (bool, bool, error) {
	return f.hasDefault, f.tun, f.policyErr
}

type fakeForms struct {
	mu        sync.Mutex
	next      int64
	startErr  error
	started   []string
	stopped   []int64
	archived  []int64
	snapshots map[int64][]json.RawMessage
}

func (f *fakeForms) StartForm(_ context.Context, ws int64, role, input string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return 0, f.startErr
	}
	if ws != organization.AuthorWorkspaceID || role != authorRole {
		return 0, fmt.Errorf("unexpected form %d %s", ws, role)
	}
	f.next++
	f.started = append(f.started, input)
	return f.next, nil
}

func (f *fakeForms) StopSession(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeForms) ArchiveSession(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, id)
	return nil
}

func (f *fakeForms) FormSnapshot(_ context.Context, id int64) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshots[id], nil
}

type fakeFindings map[int64]int64 // 漏洞 -> 组织

func (f fakeFindings) InOrg(_ context.Context, orgID, id int64) (bool, error) {
	return f[id] == orgID, nil
}

type fakeAssets map[int64]int64 // 资产 -> 组织

func (f fakeAssets) AssetsInOrg(_ context.Context, orgID int64, ids []int64) ([]int64, error) {
	var out []int64
	for _, id := range ids {
		if f[id] == orgID {
			out = append(out, id)
		}
	}
	return out, nil
}

type serviceEnv struct {
	db         *sql.DB
	runtimeDir string
	runner     *fakeRunner
	svc        *Service
	w          *journal.Writer
	orgs       *fakeOrgs
	bridges    *fakeBridges
	forms      *fakeForms
}

func newServiceEnv(t *testing.T) *serviceEnv {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL expkit service test")
	}
	db, err := pgdb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	e := &serviceEnv{
		db:         db,
		runtimeDir: t.TempDir(),
		runner:     &fakeRunner{images: map[string]bool{DefaultImage: true}},
		w:          journal.NewWriter(db, nil, nil),
		orgs:       &fakeOrgs{exists: map[int64]bool{10: true, 20: true}, excluded: map[int64]string{}},
		bridges:    &fakeBridges{refs: map[string]BridgeRef{}},
		forms:      &fakeForms{snapshots: map[int64][]json.RawMessage{}},
	}
	e.svc = NewService(Config{RuntimeDir: e.runtimeDir, ExportHost: "127.0.0.1", Runner: e.runner}, db, e.w,
		Ports{Organizations: e.orgs, Bridges: e.bridges, Forms: e.forms, Findings: fakeFindings{7: 10}, Assets: fakeAssets{41: 10, 42: 10, 43: 20}})
	return e
}

// ruleID 是测试独占的规则 ID（库在多次运行之间共用）。
func ruleID(t *testing.T) string {
	return fmt.Sprintf("t%d-%s", time.Now().UnixNano()%1e9, strings.ToLower(strings.ReplaceAll(t.Name()[4:min(len(t.Name()), 24)], "_", "-")))
}

func testDraft(id, body string) ExpkitDraft {
	return ExpkitDraft{
		ID: id,
		ProfileYAML: fmt.Sprintf(`version: 2
id: %s
name: Test Rule
description: Test rule
severity: high
category: injection
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`, id),
		Files: []DraftFile{{Path: "main.py", Content: body}},
	}
}

func (e *serviceEnv) entries(t *testing.T, kind journal.Kind, entity string) []journal.Committed {
	t.Helper()
	got, err := e.w.Entries(context.Background(), journal.Query{Kind: kind, EntityID: entity})
	if err != nil {
		t.Fatalf("journal entries: %v", err)
	}
	return got
}

func opsOf(cs []journal.Committed) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c.Entry.Op)
	}
	return out
}

func (e *serviceEnv) intake(t *testing.T, id string) Intake {
	t.Helper()
	in, err := e.svc.CreateIntake(context.Background(), journal.User("admin"), 0, CreateIntakeInput{ExpkitRuleID: id, Title: "T", Vulnerability: "V"})
	if err != nil {
		t.Fatalf("CreateIntake: %v", err)
	}
	return in
}

// snapshot 让表单会话 sessionID 交出草稿 d，返回它的摘要。
func (e *serviceEnv) snapshot(t *testing.T, sessionID int64, d ExpkitDraft) string {
	t.Helper()
	raw, _ := json.Marshal(d)
	_, sum, err := snapshotSHA(raw)
	if err != nil {
		t.Fatal(err)
	}
	e.forms.mu.Lock()
	e.forms.snapshots[sessionID] = append(e.forms.snapshots[sessionID], raw)
	e.forms.mu.Unlock()
	return sum
}

func TestCreateIntakeScopesSources(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	sess := journal.Session(88, 3, "task:t1:1")

	in, err := e.svc.CreateIntake(ctx, sess, 10, CreateIntakeInput{ExpkitRuleID: id, Title: "T", Vulnerability: "V",
		SourceOrganizationID: 20, SourceFindingID: 7, SourceAssetIDs: []int64{41, 41, 42}})
	if err != nil {
		t.Fatalf("session CreateIntake: %v", err)
	}
	if in.SourceOrganizationID != 10 || in.SourceSessionID != 88 || !slices.Equal(in.SourceAssetIDs, []int64{41, 42}) || in.Status != IntakeStatusPending {
		t.Fatalf("session intake = %+v; the source is the session's organization and itself", in)
	}
	got := e.entries(t, journal.KindExpkitIntake, journal.ID(in.ID))
	if len(got) != 1 || got[0].Entry.Op != journal.OpCreated || got[0].Entry.OrganizationID != 10 || got[0].Entry.Actor.ID != "88" ||
		got[0].Entry.Detail["rule_id"] != id || got[0].Entry.Detail["existing_rule"] != false {
		t.Fatalf("created entry = %+v", got)
	}

	for name, c := range map[string]struct {
		actor journal.Actor
		org   int64
		in    CreateIntakeInput
		want  error
	}{
		"foreign asset":       {sess, 10, CreateIntakeInput{SourceAssetIDs: []int64{43}}, ErrInvalid},
		"foreign finding":     {sess, 20, CreateIntakeInput{SourceFindingID: 7}, ErrInvalid},
		"rule lab":            {sess, organization.AuthorWorkspaceID, CreateIntakeInput{}, ErrInvalid},
		"rest session id":     {journal.User("admin"), 0, CreateIntakeInput{SourceSessionID: 5}, ErrInvalid},
		"rest missing org":    {journal.User("admin"), 0, CreateIntakeInput{SourceOrganizationID: 99}, ErrNotFound},
		"rest finding no org": {journal.User("admin"), 0, CreateIntakeInput{SourceFindingID: 7}, ErrInvalid},
	} {
		c.in.ExpkitRuleID, c.in.Title, c.in.Vulnerability = id, "T", "V"
		if _, err := e.svc.CreateIntake(ctx, c.actor, c.org, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	rest, err := e.svc.CreateIntake(ctx, journal.User("admin"), 0, CreateIntakeInput{ExpkitRuleID: id, Title: "T", Vulnerability: "V", SourceOrganizationID: 20, SourceAssetIDs: []int64{43}})
	if err != nil || rest.SourceOrganizationID != 20 || rest.SourceSessionID != 0 {
		t.Fatalf("operator CreateIntake = %+v, %v", rest, err)
	}
}

func TestApproveRecordsGateOneThenTheForm(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	in := e.intake(t, ruleID(t))

	got, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, "go ahead")
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if got.Status != IntakeStatusAuthoring || got.FormSessionID != 1 || got.ReviewNote != "go ahead" || got.DecisionNote != "" {
		t.Fatalf("approved intake = %+v", got)
	}
	if !strings.Contains(e.forms.started[0], "go ahead") {
		t.Fatalf("form input %q lacks the reviewer note", e.forms.started[0])
	}
	entries := e.entries(t, journal.KindExpkitIntake, journal.ID(in.ID))
	if ops := opsOf(entries); !slices.Equal(ops, []string{"created", "approved", "updated"}) {
		t.Fatalf("ops = %v", ops)
	}
	if entries[1].Entry.Actor.ID != "alice" || entries[1].Entry.Detail["note"] != "go ahead" || entries[2].Entry.Detail["form_session_id"] != float64(1) {
		t.Fatalf("approve entries = %+v", entries[1:])
	}
}

func TestApproveStartFailureLeavesARetryableAuthoring(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	in := e.intake(t, ruleID(t))

	e.forms.startErr = errors.New("runtime down")
	if _, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, ""); err == nil {
		t.Fatal("Approve with a failing form start succeeded")
	}
	mid, _ := e.svc.GetIntake(ctx, in.ID)
	if mid.Status != IntakeStatusAuthoring || mid.FormSessionID != 0 || e.actorOf(t, in.ID, journal.OpApproved) != "alice" {
		t.Fatalf("intake after a failed start = %+v; want authoring without a form", mid)
	}
	e.forms.startErr = nil
	got, err := e.svc.Approve(ctx, journal.User("bob"), in.ID, "")
	if err != nil || got.FormSessionID != 1 || e.actorOf(t, in.ID, journal.OpApproved) != "alice" {
		t.Fatalf("retry = %+v, %v; want the form stored and the first approver kept", got, err)
	}
	if len(e.forms.stopped) != 0 {
		t.Fatalf("a retry without a previous form stopped %v", e.forms.stopped)
	}
}

func TestReapproveStopsTheOldFormAfterCommit(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	in := e.intake(t, ruleID(t))
	if _, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, "first"); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Approve(ctx, journal.User("bob"), in.ID, "again")
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got.FormSessionID != 2 || e.actorOf(t, in.ID, journal.OpApproved) != "alice" || got.ReviewNote != "first" {
		t.Fatalf("reopened intake = %+v; the first approval stays as recorded", got)
	}
	if !slices.Equal(e.forms.stopped, []int64{1}) || !slices.Equal(e.forms.archived, []int64{1}) {
		t.Fatalf("stopped %v archived %v; want the old form 1", e.forms.stopped, e.forms.archived)
	}
	entries := e.entries(t, journal.KindExpkitIntake, journal.ID(in.ID))
	last := entries[len(entries)-1].Entry
	if last.Op != journal.OpApproved || last.Actor.ID != "bob" || last.Detail["retry"] != true || last.Detail["form_session_id"] != float64(2) {
		t.Fatalf("reopen entry = %+v", last)
	}
}

func TestApproveConflictsOnTheAuthoringSlot(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	a, b := e.intake(t, id), e.intake(t, id)
	if _, err := e.svc.Approve(ctx, journal.User("alice"), a.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Approve(ctx, journal.User("alice"), b.ID, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("second authoring for the same rule err = %v, want ErrConflict", err)
	}
	if len(e.forms.started) != 1 {
		t.Fatalf("a refused approval started a form (%d forms)", len(e.forms.started))
	}
	if cur, _ := e.svc.GetIntake(ctx, b.ID); cur.Status != IntakeStatusPending || e.actorOf(t, b.ID, journal.OpApproved) != "" {
		t.Fatalf("refused intake = %+v", cur)
	}
}

func TestRejectKeepsBothGateNotes(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	pending, authoring := e.intake(t, id), e.intake(t, id+"-b")
	if _, err := e.svc.Approve(ctx, journal.User("alice"), authoring.ID, "ok"); err != nil {
		t.Fatal(err)
	}
	r1, err := e.svc.Reject(ctx, journal.User("bob"), pending.ID, "duplicate")
	if err != nil || r1.Status != IntakeStatusRejected || e.actorOf(t, pending.ID, journal.OpRejected) != "bob" || r1.DecisionNote != "duplicate" ||
		e.actorOf(t, pending.ID, journal.OpApproved) != "" {
		t.Fatalf("reject pending = %+v, %v", r1, err)
	}
	r2, err := e.svc.Reject(ctx, journal.User("carol"), authoring.ID, "")
	if err != nil || e.actorOf(t, authoring.ID, journal.OpRejected) != "carol" || e.actorOf(t, authoring.ID, journal.OpApproved) != "alice" || r2.ReviewNote != "ok" {
		t.Fatalf("reject authoring = %+v, %v; the gate one note stays", r2, err)
	}
	if _, err := e.svc.Reject(ctx, journal.User("bob"), pending.ID, ""); !errors.Is(err, ErrIntakeClosed) {
		t.Fatalf("second reject err = %v, want ErrIntakeClosed", err)
	}
	for in, stage := range map[int64]string{pending.ID: "review", authoring.ID: "final"} {
		got := e.entries(t, journal.KindExpkitIntake, journal.ID(in))
		last := got[len(got)-1].Entry
		if last.Op != journal.OpRejected || last.Detail["stage"] != stage {
			t.Errorf("intake %d reject entry = %+v, want stage %s", in, last, stage)
		}
	}
	if len(e.forms.stopped) != 0 {
		t.Fatalf("reject stopped forms inline: %v", e.forms.stopped)
	}
	if err := e.svc.CloseIntakeForm(ctx, authoring.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CloseIntakeForm(ctx, authoring.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CloseIntakeForm(ctx, pending.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.forms.stopped, []int64{1, 1}) || !slices.Equal(e.forms.archived, []int64{1, 1}) {
		t.Fatalf("CloseIntakeForm stopped %v archived %v", e.forms.stopped, e.forms.archived)
	}
}

func TestInstallRequiresAuthoringAndTheReviewedSnapshot(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	in := e.intake(t, id)
	if _, err := e.svc.Install(ctx, journal.User("bob"), in.ID, InstallInput{SHA256: "x"}); !errors.Is(err, ErrIntakeClosed) {
		t.Fatalf("install of a pending intake err = %v, want ErrIntakeClosed", err)
	}
	approved, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	reviewed := e.snapshot(t, approved.FormSessionID, testDraft(id, "print('reviewed')\n"))
	if _, err := e.svc.Install(ctx, journal.User("bob"), in.ID, InstallInput{SHA256: strings.Repeat("0", 64)}); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("install of an unreviewed sha err = %v, want ErrSnapshotChanged", err)
	}
	snap, err := e.svc.Snapshot(ctx, in.ID)
	if err != nil || snap.SHA256 != reviewed || len(snap.Items) != 1 || snap.Items[0].Validation == nil || !snap.Items[0].Validation.Valid {
		t.Fatalf("Snapshot = %+v, %v", snap, err)
	}

	res, err := e.svc.Install(ctx, journal.User("bob"), in.ID, InstallInput{SHA256: reviewed})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if res.Intake.Status != IntakeStatusInstalled || res.Intake.InstalledSHA256 != reviewed || e.actorOf(t, in.ID, journal.OpInstalled) != "bob" ||
		e.actorOf(t, in.ID, journal.OpApproved) != "alice" {
		t.Fatalf("installed intake = %+v", res.Intake)
	}
	src, err := e.svc.ReadSource(ctx, id)
	if err != nil || !strings.Contains(src.Files[0].Content, "reviewed") {
		t.Fatalf("installed source = %+v, %v; want the reviewed snapshot", src, err)
	}
	if ops := opsOf(e.entries(t, journal.KindExpkitIntake, journal.ID(in.ID))); ops[len(ops)-1] != "installed" {
		t.Fatalf("intake ops = %v", ops)
	}
	rules := e.entries(t, journal.KindExpkitRule, id)
	if len(rules) != 1 || rules[0].Entry.Op != journal.OpInstalled || rules[0].Entry.OrganizationID != 0 ||
		rules[0].Entry.Detail["intake_id"] != float64(in.ID) || rules[0].Entry.Detail["sha256"] != reviewed {
		t.Fatalf("rule entries = %+v", rules)
	}
	if _, err := e.svc.Install(ctx, journal.User("bob"), in.ID, InstallInput{SHA256: reviewed}); !errors.Is(err, ErrIntakeClosed) {
		t.Fatalf("second install err = %v, want ErrIntakeClosed", err)
	}
}

// 上一次安装写完了规则目录而录入没记上：再安装时文件一步跳过（不要求覆盖），录入补记为 installed。
func TestInstallRetryAfterTheFileStepCompletes(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	in := e.intake(t, id)
	approved, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	d := testDraft(id, "print('same')\n")
	sum := e.snapshot(t, approved.FormSessionID, d)
	if _, err := e.svc.installDraft(ctx, d, false); err != nil {
		t.Fatalf("pre-install the files: %v", err)
	}
	res, err := e.svc.Install(ctx, journal.User("bob"), in.ID, InstallInput{SHA256: sum})
	if err != nil || res.Intake.Status != IntakeStatusInstalled || res.Overrode {
		t.Fatalf("retry Install = %+v, %v", res, err)
	}
	other := e.intake(t, id)
	approved2, err := e.svc.Approve(ctx, journal.User("alice"), other.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	sum2 := e.snapshot(t, approved2.FormSessionID, testDraft(id, "print('different')\n"))
	if _, err := e.svc.Install(ctx, journal.User("bob"), other.ID, InstallInput{SHA256: sum2}); !errors.Is(err, ErrConflict) {
		t.Fatalf("different content without override err = %v, want ErrConflict", err)
	}
}

func TestCleanupRestoresTheBackupWhenTheRuleIsMissing(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	backup := filepath.Join(TempDir(e.runtimeDir), ".backup-lost-rule-abcdefghij")
	writeRuleInDir(t, filepath.Dir(backup), filepath.Base(backup), "version: 2\nid: lost-rule\n")
	kept := filepath.Join(TempDir(e.runtimeDir), ".backup-kept-rule-abcdefghij")
	writeRuleInDir(t, filepath.Dir(kept), filepath.Base(kept), "version: 2\nid: kept-rule\n")
	writeRule(t, e.runtimeDir, "kept-rule", "version: 2\nid: kept-rule\nname: current\n")

	if _, err := e.svc.CleanupOrphans(ctx); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(RulesDir(e.runtimeDir), "lost-rule", "profile.yaml")); err != nil || !strings.Contains(string(raw), "lost-rule") {
		t.Fatalf("lost-rule was not restored from its backup: %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(RulesDir(e.runtimeDir), "kept-rule", "profile.yaml")); !strings.Contains(string(raw), "current") {
		t.Fatalf("the installed kept-rule was replaced by its backup")
	}
	if entries, _ := os.ReadDir(TempDir(e.runtimeDir)); len(entries) != 0 {
		t.Fatalf("temp dir still holds %v", entries)
	}
}

func TestOverrideOrDeleteWhileRunningIsBusy(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	if _, err := e.svc.installDraft(ctx, testDraft(id, "print(1)\n"), false); err != nil {
		t.Fatal(err)
	}
	running, release := make(chan struct{}), make(chan struct{})
	e.runner.runFn = func(context.Context, docker.RunSpec, func([]byte)) (docker.RunOutcome, error) {
		close(running)
		<-release
		return docker.RunOutcome{ExitCode: 2}, nil
	}
	done := make(chan error)
	go func() {
		_, err := e.svc.Run(ctx, journal.Session(5, 0, ""), 10, RunRequest{RuleID: id, Target: "https://app.example.com"}, nil)
		done <- err
	}()
	<-running
	if _, err := e.svc.DeleteRule(ctx, journal.User("bob"), id); !errors.Is(err, ErrRuleBusy) {
		t.Fatalf("DeleteRule while running err = %v, want ErrRuleBusy", err)
	}
	in := e.intake(t, id)
	approved, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	sum := e.snapshot(t, approved.FormSessionID, testDraft(id, "print(2)\n"))
	if _, err := e.svc.Install(ctx, journal.User("bob"), in.ID, InstallInput{SHA256: sum, AllowOverride: true}); !errors.Is(err, ErrRuleBusy) {
		t.Fatalf("override while running err = %v, want ErrRuleBusy", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	restored, err := e.svc.DeleteRule(ctx, journal.User("bob"), id)
	if err != nil || restored {
		t.Fatalf("DeleteRule after the run = %v, %v", restored, err)
	}
	got := e.entries(t, journal.KindExpkitRule, id)
	if ops := opsOf(got); !slices.Equal(ops, []string{"ran", "deleted"}) || got[1].Entry.Actor.ID != "bob" || got[1].Entry.Detail["restored"] != false {
		t.Fatalf("rule entries = %+v", got)
	}
}

func TestRunGatesTheTargetAndJournalsTheVerdict(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	if _, err := e.svc.installDraft(ctx, testDraft(id, "print(1)\n"), false); err != nil {
		t.Fatal(err)
	}
	e.svc.bridge = &bridgeSupport{helperBin: func(string) ([]byte, error) { return []byte("helper"), nil },
		serveConn: func(context.Context, int64, net.Conn) {}}
	e.bridges.refs["lab"] = BridgeRef{ID: 12, Name: "lab", Enabled: true, Tun: true}
	e.bridges.refs["off"] = BridgeRef{ID: 13, Name: "off"}
	e.orgs.excluded[10] = "gov.example"
	sess := journal.Session(5, 2, "task:t9:1")

	if _, err := e.svc.Run(ctx, sess, 10, RunRequest{RuleID: id, Target: "https://gov.example/x"}, nil); !errors.As(err, new(organization.ExcludedError)) {
		t.Fatalf("excluded target err = %v, want organization.ExcludedError", err)
	}
	for name, c := range map[string]struct {
		org    int64
		bridge string
		want   error
	}{
		"rule lab":        {organization.AuthorWorkspaceID, "", ErrInvalid},
		"missing org":     {99, "", ErrNotFound},
		"unknown bridge":  {10, "nope", ErrBridgeInvalid},
		"disabled bridge": {10, "off", ErrBridgeInvalid},
	} {
		if _, err := e.svc.Run(ctx, sess, c.org, RunRequest{RuleID: id, Target: "https://app.example.com", Bridge: c.bridge}, nil); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if _, err := e.svc.Run(ctx, sess, 10, RunRequest{RuleID: id, Target: "https://app.example.com", Timeout: 601}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("timeout 601 err = %v, want ErrInvalid", err)
	}
	if n := len(e.entries(t, journal.KindExpkitRule, id)); n != 0 {
		t.Fatalf("refused runs recorded %d entries", n)
	}

	e.runner.runFn = func(context.Context, docker.RunSpec, func([]byte)) (docker.RunOutcome, error) {
		return docker.RunOutcome{ExitCode: 0}, nil
	}
	res, err := e.svc.Run(ctx, sess, 10, RunRequest{RuleID: id, Target: "https://app.example.com", Bridge: "lab"}, nil)
	if err != nil || res.Verdict != "vulnerable" {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	spec := e.runner.lastSpec
	if !slices.Contains(spec.Env, "http_proxy=http://12:@127.0.0.1:1080") || spec.Network != "none" || spec.Timeout != time.Minute {
		t.Fatalf("run spec env %v network %q timeout %v; want bridge #12, its tun, and the profile's timeout", spec.Env, spec.Network, spec.Timeout)
	}
	got := e.entries(t, journal.KindExpkitRule, id)
	if len(got) != 1 {
		t.Fatalf("entries = %+v", got)
	}
	ran := got[0].Entry
	if ran.Op != journal.OpRan || ran.OrganizationID != 10 || ran.Actor != sess || ran.Detail["verdict"] != "vulnerable" ||
		ran.Detail["bridge_id"] != float64(12) || ran.Detail["target"] != "https://app.example.com" || ran.Detail["exit_code"] != float64(0) {
		t.Fatalf("ran entry = %+v", ran)
	}
	if spec.NetSetup == nil || !spec.NetSetup.Tun || spec.BridgeRelay == nil {
		t.Fatalf("a TUN run gets a TUN device and a relay: network setup %+v relay %v", spec.NetSetup, spec.BridgeRelay)
	}
	// 不走网桥（组织也没有默认网桥）的规则直接联网：先隔离宿主路由再执行，用的是辅助容器自己的那份程序。
	if _, err := e.svc.Run(ctx, sess, 10, RunRequest{RuleID: id, Target: "https://app.example.com"}, nil); err != nil {
		t.Fatal(err)
	}
	spec = e.runner.lastSpec
	if spec.Network != IsolatedNetwork || spec.BridgeRelay != nil || spec.NetSetup == nil || spec.NetSetup.Tun || string(spec.NetSetup.Helper) != "helper" || !strings.Contains(spec.Name, "-expkit-") {
		t.Fatalf("direct run spec network %q relay %v network setup %+v name %q", spec.Network, spec.BridgeRelay, spec.NetSetup, spec.Name)
	}
}

// 组织的默认网桥为 TUN 模式时：指定未开 TUN 模式的网桥仍无网卡，声明回调端口的规则拒绝执行；策略读不出来也拒绝，不会直接联网。
func TestRunHonoursTheOrganizationsTunDefault(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id, listening := ruleID(t), ruleID(t)+"-ports"
	ports := testDraft(listening, "print(1)\n")
	ports.ProfileYAML = strings.Replace(ports.ProfileYAML, "ports: []", "ports:\n  - name: http\n    protocol: tcp", 1)
	for _, d := range []ExpkitDraft{testDraft(id, "print(1)\n"), ports} {
		if _, err := e.svc.installDraft(ctx, d, false); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.bridge = &bridgeSupport{helperBin: func(string) ([]byte, error) { return []byte("helper"), nil },
		serveConn: func(context.Context, int64, net.Conn) {}}
	e.bridges.refs["vpc"] = BridgeRef{ID: 14, Name: "vpc", Enabled: true}
	e.bridges.hasDefault, e.bridges.tun = true, true
	runs := 0
	e.runner.runFn = func(context.Context, docker.RunSpec, func([]byte)) (docker.RunOutcome, error) {
		runs++
		return docker.RunOutcome{ExitCode: 0}, nil
	}
	sess := journal.Session(5, 2, "task:t9:1")
	req := RunRequest{RuleID: id, Target: "https://app.example.com", Bridge: "vpc"}
	if _, err := e.svc.Run(ctx, sess, 10, req, nil); err != nil || e.runner.lastSpec.Network != "none" {
		t.Fatalf("a named bridge under a tun default runs on network %q (%v), want none", e.runner.lastSpec.Network, err)
	}
	if _, err := e.svc.Run(ctx, sess, 10, RunRequest{RuleID: listening, Target: "https://app.example.com"}, nil); !errors.Is(err, ErrTunPorts) {
		t.Fatalf("a rule with callback ports under tun: err = %v, want ErrTunPorts", err)
	}
	e.bridges.policyErr = errors.New("db down")
	if _, err := e.svc.Run(ctx, sess, 10, RunRequest{RuleID: id, Target: "https://app.example.com"}, nil); !errors.Is(err, e.bridges.policyErr) {
		t.Fatalf("an unreadable policy: err = %v, want it to refuse", err)
	}
	if runs != 1 {
		t.Fatalf("%d containers ran, want 1", runs)
	}
}

func TestDryRunAppliesGlobalExclusions(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	id := ruleID(t)
	in := e.intake(t, id)
	approved, err := e.svc.Approve(ctx, journal.User("alice"), in.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	author := journal.Session(approved.FormSessionID, 0, "")
	e.orgs.excluded[0] = "gov.example"
	d := testDraft(id, "print(1)\n")
	if _, err := e.svc.DryRun(ctx, author, organization.AuthorWorkspaceID, d, RunRequest{Target: "https://gov.example"}, nil); !errors.As(err, new(organization.ExcludedError)) {
		t.Fatalf("excluded dry run err = %v, want organization.ExcludedError", err)
	}
	if _, err := e.svc.DryRun(ctx, author, 10, d, RunRequest{Target: "https://app.example.com"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dry run outside the rule lab err = %v, want ErrInvalid", err)
	}
	res, err := e.svc.DryRun(ctx, author, organization.AuthorWorkspaceID, d, RunRequest{Target: "https://app.example.com"}, nil)
	if err != nil || res.Verdict != "vulnerable" {
		t.Fatalf("DryRun = %+v, %v", res, err)
	}
	got := e.entries(t, journal.KindExpkitRule, id)
	if len(got) != 1 || got[0].Entry.Op != journal.OpDryRan || got[0].Entry.OrganizationID != 0 || got[0].Entry.Detail["intake_id"] != float64(in.ID) {
		t.Fatalf("dry_ran entries = %+v", got)
	}
}

func TestRewriteIntakeAssetRefsInTheOwnersTx(t *testing.T) {
	e := newServiceEnv(t)
	ctx := context.Background()
	in, err := e.svc.CreateIntake(ctx, journal.Session(9, 0, ""), 10, CreateIntakeInput{ExpkitRuleID: ruleID(t), Title: "T", Vulnerability: "V", SourceAssetIDs: []int64{41, 42}})
	if err != nil {
		t.Fatal(err)
	}
	actor := journal.User("bob")
	if err := e.w.InTx(ctx, func(tx *journal.Tx) error {
		return e.svc.RewriteIntakeAssetRefsTx(ctx, tx, actor, map[int64]int64{41: 0, 42: 44})
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.GetIntake(ctx, in.ID)
	if !slices.Equal(got.SourceAssetIDs, []int64{44}) {
		t.Fatalf("source_asset_ids = %v, want [44]", got.SourceAssetIDs)
	}
	entries := e.entries(t, journal.KindExpkitIntake, journal.ID(in.ID))
	last := entries[len(entries)-1].Entry
	if last.Op != journal.OpUpdated || last.OrganizationID != 10 || last.Actor != actor {
		t.Fatalf("rewrite entry = %+v", last)
	}
}

// actorOf 是录入的流水里第一条 op 条目的发起人编号（谁在何时审批只记在流水里）。
func (e *serviceEnv) actorOf(t *testing.T, id int64, op journal.Op) string {
	t.Helper()
	for _, c := range e.entries(t, journal.KindExpkitIntake, journal.ID(id)) {
		if c.Entry.Op == op {
			return c.Entry.Actor.ID
		}
	}
	return ""
}
