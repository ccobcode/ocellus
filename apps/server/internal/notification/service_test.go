package notification

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb/pgdbtest"
)

var testDB *sql.DB

func TestMain(m *testing.M) { os.Exit(pgdbtest.Main(m, "notification", &testDB)) }

var admin = journal.User("admin")

// fakeSealer 以可逆的前缀代替加密。
type fakeSealer struct{}

func (fakeSealer) Seal(plain string) (string, error) { return "sealed:" + plain, nil }
func (fakeSealer) Open(sealed string) (string, error) {
	plain, ok := strings.CutPrefix(sealed, "sealed:")
	if !ok {
		return "", errors.New("invalid sealed value")
	}
	return plain, nil
}

// fakeSender 记下发出的消息；answers 依次作为每次发送的结果，用完后都成功。
type fakeSender struct {
	mu      sync.Mutex
	answers []error
	sent    []string // "<chat> <secret> <title>"
	bodies  []string
	max     int
}

func (f *fakeSender) check(settings map[string]string, secret string) (map[string]string, error) {
	if settings["chat"] == "" || secret == "" {
		return nil, invalid(Error{Key: "notification.telegram.chatInvalid", Msg: "chat and secret are required"})
	}
	return map[string]string{"chat": settings["chat"]}, nil
}

func (f *fakeSender) limit() int {
	if f.max > 0 {
		return f.max
	}
	return 4000
}

func (f *fakeSender) send(_ context.Context, settings map[string]string, secret string, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.answers) > 0 {
		err := f.answers[0]
		f.answers = f.answers[1:]
		if err != nil {
			return err
		}
	}
	f.sent = append(f.sent, settings["chat"]+" "+secret+" "+m.Title)
	f.bodies = append(f.bodies, m.Body)
	return nil
}

func (f *fakeSender) titles() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.sent...)
}

// newTestService 返回清空过通知表、以 fakeSender 充当 "fake" 服务的 Service。
func newTestService(t *testing.T) (*Service, *fakeSender) {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	if _, err := testDB.Exec(`TRUNCATE notification_channels, notification_deliveries, notification_work`); err != nil {
		t.Fatal(err)
	}
	s := NewService(testDB, journal.NewWriter(testDB, nil, nil), fakeSealer{}, nil)
	f := &fakeSender{}
	s.senders["fake"] = f
	s.backoff = func(int) time.Duration { return 0 }
	return s, f
}

func testOrg(t *testing.T) int64 {
	t.Helper()
	var id int64
	name := fmt.Sprintf("org-%d", rand.Int64())
	if err := testDB.QueryRow(`INSERT INTO organizations (key, name) VALUES ($1, $1) RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func form(chat string) Input {
	return Input{Name: "Security", Kind: "fake", Settings: map[string]string{"chat": chat}, Secret: "token", Locale: "zh-CN",
		Enabled: true, Events: Events, MinSeverity: "low"}
}

func mustCreate(t *testing.T, s *Service, in Input) Channel {
	t.Helper()
	c, err := s.Create(context.Background(), admin, in)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// drain 连续投递到没有到期的消息为止。
func drain(t *testing.T, s *Service) {
	t.Helper()
	for range 50 {
		wait, err := s.pass(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if wait > 0 {
			return
		}
	}
	t.Fatal("deliveries never settled")
}

func errorKey(err error) string {
	e, _ := errors.AsType[Error](err)
	return e.Key
}

func finding(org int64, severity string) Finding {
	return Finding{ID: rand.Int64(), OrganizationID: org, Organization: "Acme", Key: "F-1", Title: "SQL injection", Severity: severity,
		Status: "draft", Summary: "The id parameter is concatenated.", Targets: []string{"a.example.com:443"}, CreatedAt: time.Now()}
}

// 凭据只存密文，不随渠道返回，也不进流水；更新时留空沿用已存凭据，填写则替换。
func TestTheSecretIsWriteOnly(t *testing.T) {
	s, f := newTestService(t)
	ctx := context.Background()
	c := mustCreate(t, s, form("1"))
	var stored string
	if err := testDB.QueryRow(`SELECT secret FROM notification_channels WHERE id = $1`, c.ID).Scan(&stored); err != nil || stored != "sealed:token" {
		t.Fatalf("stored secret %q, %v", stored, err)
	}
	in := form("2")
	in.Secret = ""
	if _, err := s.Update(ctx, admin, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.Test(ctx, c.ID, in); err != nil {
		t.Fatal(err)
	}
	in.Secret = "rotated"
	if _, err := s.Update(ctx, admin, c.ID, in); err != nil {
		t.Fatal(err)
	}
	in.Secret = ""
	if err := s.Test(ctx, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.titles(), "\n"); got != "2 token 🔔 [测试通知] · Ocellus\nSecurity\n2 rotated 🔔 [测试通知] · Ocellus\nSecurity" {
		t.Fatalf("sent:\n%s", got)
	}
	if err := s.Test(ctx, 0, in); errorKey(err) != "notification.telegram.chatInvalid" {
		t.Fatalf("a new channel needs a secret: %v", err)
	}
	var logged string
	if err := testDB.QueryRow(`SELECT string_agg(detail::text, '') FROM journal WHERE kind = $1 AND entity_id = $2`,
		journal.KindNotificationChannel, journal.ID(c.ID)).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logged, "token") || strings.Contains(logged, "rotated") || !strings.Contains(logged, "secret") {
		t.Fatalf("journal details: %s", logged)
	}
}

func TestInvalidFormsAreRejected(t *testing.T) {
	s, _ := newTestService(t)
	for key, change := range map[string]func(*Input){
		"notification.nameInvalid":          func(in *Input) { in.Name = " " },
		"notification.kindInvalid":          func(in *Input) { in.Kind = "pager" },
		"notification.localeInvalid":        func(in *Input) { in.Locale = "fr" },
		"notification.severityInvalid":      func(in *Input) { in.MinSeverity = "all" },
		"notification.eventInvalid":         func(in *Input) { in.Events = []string{"survey_done"} },
		"notification.telegram.chatInvalid": func(in *Input) { in.Settings = nil },
	} {
		in := form("1")
		change(&in)
		if _, err := s.Create(context.Background(), admin, in); errorKey(err) != key {
			t.Errorf("want %s, got %v", key, err)
		}
	}
	if _, err := s.Update(context.Background(), admin, 1<<40, form("1")); errorKey(err) != "notification.notFound" {
		t.Errorf("update a missing channel: %v", err)
	}
	if err := s.Delete(context.Background(), admin, 1<<40); errorKey(err) != "notification.notFound" {
		t.Errorf("delete a missing channel: %v", err)
	}
}

// 渠道只收到自己订阅的事件与接收范围内的等级；确认通知至多一次，等级上调后补发。
func TestFindingsFollowTheChannelsScope(t *testing.T) {
	s, f := newTestService(t)
	ctx := context.Background()
	org := testOrg(t)
	mustCreate(t, s, form("all"))
	high := form("high")
	high.MinSeverity, high.Events, high.Locale = "high", []string{EventFindingChanged}, "en"
	mustCreate(t, s, high)
	off := form("off")
	off.Enabled = false
	mustCreate(t, s, off)

	notify := func(fd Finding, what FindingEvent, journalID int64) {
		t.Helper()
		if err := s.NotifyFinding(ctx, FindingChange{FindingID: fd.ID, What: what, JournalID: journalID, At: time.Now()}, fd); err != nil {
			t.Fatal(err)
		}
	}
	fd := finding(org, "medium")
	fd.Status = "confirmed"
	notify(fd, FindingConfirmed, 1)
	notify(fd, FindingConfirmed, 1)
	fd.Severity = "critical"
	notify(fd, FindingConfirmed, 2)
	fd.Status = "fixed"
	notify(fd, FindingFixed, 3)
	notify(fd, FindingFixed, 3)
	drain(t, s)
	got := map[string]int{}
	for _, sent := range f.titles() {
		got[sent]++
	}
	want := map[string]int{
		"all token 🟡 [中危] · Ocellus\n漏洞已确认：SQL injection":                     1,
		"high token 🔴 [Critical] · Ocellus\nFinding confirmed: SQL injection": 1,
		"high token 🔴 [Critical] · Ocellus\nFinding fixed: SQL injection":     1,
		"all token 🔴 [严重] · Ocellus\n漏洞已修复：SQL injection":                     1,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("sent %v, want %v", got, want)
	}
	if body := f.bodies[0]; !strings.Contains(body, "状态：") && !strings.Contains(body, "Status: ") {
		t.Fatalf("body: %s", body)
	}
}

// 渠道不补发它开始接收之前的事：新建、重新启用与增订事件都从此刻算起；停用时丢弃未发的消息。
func TestAChannelStartsFromNow(t *testing.T) {
	s, f := newTestService(t)
	ctx := context.Background()
	org := testOrg(t)
	past := func(id string, ago time.Duration) Goal {
		return Goal{ID: id, Code: "G1", Title: id, Status: "met", ClosedAt: time.Now().Add(-ago)}
	}
	in := form("1")
	in.Events = []string{EventFindingChanged}
	c := mustCreate(t, s, in)
	if _, err := testDB.Exec(`UPDATE notification_channels SET since = now() - interval '1 hour' WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	in.Events = Events
	if _, err := s.Update(ctx, admin, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.NotifyGoal(ctx, org, "Acme", past("before", time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.NotifyGoal(ctx, org, "Acme", past("pending", -time.Second)); err != nil {
		t.Fatal(err)
	}
	in.Enabled = false
	if _, err := s.Update(ctx, admin, c.ID, in); err != nil {
		t.Fatal(err)
	}
	in.Enabled = true
	if _, err := s.Update(ctx, admin, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.NotifyGoal(ctx, org, "Acme", past("after", -2*time.Second)); err != nil {
		t.Fatal(err)
	}
	drain(t, s)
	if got := f.titles(); len(got) != 1 || got[0] != "1 token ✅ [目标已达成] · Ocellus\nafter" {
		t.Fatalf("sent %v", got)
	}
}

func channelState(t *testing.T, id int64) (lastError string, sent bool) {
	t.Helper()
	if err := testDB.QueryRow(`SELECT last_error, last_sent_at IS NOT NULL FROM notification_channels WHERE id = $1`, id).Scan(&lastError, &sent); err != nil {
		t.Fatal(err)
	}
	return lastError, sent
}

// 失败的消息退避重试并挡住后面的，次序不乱；重试无用的立即了结，不挡后面的；渠道上留着最近的失败原因，成功后清空。
func TestDeliveriesRetryInOrder(t *testing.T) {
	s, f := newTestService(t)
	ctx := context.Background()
	org := testOrg(t)
	c := mustCreate(t, s, form("1"))
	for i := range 3 {
		if err := s.NotifyGoal(ctx, org, "Acme", Goal{ID: fmt.Sprint(i), Title: fmt.Sprint(i), ClosedAt: time.Now().Add(time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	f.answers = []error{&sendError{msg: "unreachable"}, &sendError{msg: "unreachable"}, nil, &sendError{msg: "rejected", permanent: true}}
	if _, err := s.pass(ctx); err != nil {
		t.Fatal(err)
	}
	if e, sent := channelState(t, c.ID); e != "unreachable" || sent {
		t.Fatalf("after a failure: %q %v", e, sent)
	}
	drain(t, s)
	if got := strings.Join(f.titles(), ","); got != "1 token ✅ [目标已达成] · Ocellus\n0,1 token ✅ [目标已达成] · Ocellus\n2" {
		t.Fatalf("sent %s", got)
	}
	if e, sent := channelState(t, c.ID); e != "" || !sent {
		t.Fatalf("after a success: %q %v", e, sent)
	}
}

// 次数用尽后放弃；限流时按服务给的时长再发，不计次数。
func TestAttemptsAreCappedAndRateLimitsWait(t *testing.T) {
	s, f := newTestService(t)
	ctx := context.Background()
	org := testOrg(t)
	c := mustCreate(t, s, form("1"))
	if err := s.NotifyGoal(ctx, org, "Acme", Goal{ID: "g", Title: "g", ClosedAt: time.Now().Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	f.answers = []error{&sendError{msg: "slow down", retryAfter: time.Hour}}
	if _, err := s.pass(ctx); err != nil {
		t.Fatal(err)
	}
	var attempts int
	var wait time.Duration
	var next time.Time
	if err := testDB.QueryRow(`SELECT attempts, next_attempt_at FROM notification_deliveries WHERE channel_id = $1`, c.ID).Scan(&attempts, &next); err != nil {
		t.Fatal(err)
	}
	if wait = time.Until(next); attempts != 0 || wait < 50*time.Minute {
		t.Fatalf("rate limited: %d attempts, next in %s", attempts, wait)
	}
	if e, _ := channelState(t, c.ID); e != "" {
		t.Fatalf("a rate limit is no failure: %q", e)
	}
	for range maxAttempts + 5 {
		f.answers = append(f.answers, errors.New("down"))
	}
	if _, err := testDB.Exec(`UPDATE notification_deliveries SET next_attempt_at = now()`); err != nil {
		t.Fatal(err)
	}
	drain(t, s)
	var done bool
	if err := testDB.QueryRow(`SELECT attempts, done_at IS NOT NULL FROM notification_deliveries WHERE channel_id = $1`, c.ID).Scan(&attempts, &done); err != nil {
		t.Fatal(err)
	}
	if attempts != maxAttempts || !done || len(f.titles()) != 0 {
		t.Fatalf("attempts %d, done %v, sent %v", attempts, done, f.titles())
	}
}

func TestTestReportsTheServicesReason(t *testing.T) {
	s, f := newTestService(t)
	f.answers = []error{&sendError{msg: "chat not found", permanent: true}}
	err := s.Test(context.Background(), 0, form("1"))
	e, ok := errors.AsType[Error](err)
	if !ok || e.Status != http.StatusUnprocessableEntity || e.Key != "notification.sendFailed" || e.Args["reason"] != "chat not found" {
		t.Fatalf("got %#v", err)
	}
}

// 组织持续空闲满 StopGrace 才算停止，其间恢复工作则重新计；汇报与了结在同一事务，各段工作各报一次。
func TestWorkStopsAfterTheGracePeriod(t *testing.T) {
	s, f := newTestService(t)
	ctx := context.Background()
	a, b := testOrg(t), testOrg(t)
	mustCreate(t, s, form("1"))
	observe := func(working ...int64) []Work {
		t.Helper()
		out, err := s.ObserveWork(ctx, working)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	idleFor := func(d time.Duration) {
		t.Helper()
		if _, err := testDB.Exec(`UPDATE notification_channels SET since = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if _, err := testDB.Exec(`UPDATE notification_work SET idle_at = $1 WHERE idle_at IS NOT NULL`, time.Now().Add(-d)); err != nil {
			t.Fatal(err)
		}
	}
	if got := observe(a, b); len(got) != 0 {
		t.Fatalf("working: %v", got)
	}
	if got := observe(b); len(got) != 0 {
		t.Fatalf("just idle: %v", got)
	}
	idleFor(StopGrace / 2)
	observe(a, b)
	observe(b)
	idleFor(StopGrace / 2)
	if got := observe(b); len(got) != 0 {
		t.Fatalf("still within the grace period: %v", got)
	}
	idleFor(StopGrace + time.Second)
	got := observe(b)
	if len(got) != 1 || got[0].OrganizationID != a {
		t.Fatalf("stopped: %v", got)
	}
	report := &Report{
		Goals: []Goal{{Code: "G1", Title: "Reach the DC", Status: "met"}, {Code: "G2", Title: "Map the DMZ", Status: "open"}},
		Tasks: []Task{{Code: "T1", Title: "Scan", Status: "succeeded", CreatedAt: time.Unix(1, 0)}, {Code: "T2", Title: "Log in", Status: "failed", CreatedAt: time.Unix(2, 0)}},
	}
	if err := s.CloseWork(ctx, got[0], "Acme", report); err != nil {
		t.Fatal(err)
	}
	if got := observe(b); len(got) != 0 {
		t.Fatalf("closed work comes back: %v", got)
	}
	drain(t, s)
	want := "最新任务（2）\n• [失败] T2 Log in\n• [完成] T1 Scan\n\n目标（2）\n• [进行中] G2 Map the DMZ\n• [已达成] G1 Reach the DC"
	if titles := f.titles(); len(titles) != 1 || titles[0] != "1 token ⏹️ [工作停止] · Ocellus\nAcme" || f.bodies[0] != want {
		t.Fatalf("sent %v:\n%s", titles, f.bodies)
	}
}

// 超出单条上限的汇报按行拆成带序号的多条，逐条发送，内容不丢。
func TestLongReportsAreSplit(t *testing.T) {
	s, f := newTestService(t)
	f.max = 300
	org := testOrg(t)
	mustCreate(t, s, form("1"))
	r := &Report{}
	for i := range 40 {
		r.Goals = append(r.Goals, Goal{Code: fmt.Sprintf("G%d", i), Title: "目标 " + strings.Repeat("x", i), Status: "open"})
	}
	if err := s.CloseWork(context.Background(), Work{OrganizationID: org, IdleAt: time.Now().Add(time.Second)}, "Acme", r); err != nil {
		t.Fatal(err)
	}
	drain(t, s)
	titles := f.titles()
	if len(titles) < 2 || !strings.HasSuffix(titles[0], fmt.Sprintf("(1/%d)", len(titles))) {
		t.Fatalf("parts: %v", titles)
	}
	for i, body := range f.bodies {
		if n := textLen(titles[i]) + textLen(body); n > f.max+len("1 token ") {
			t.Errorf("part %d is %d long", i, n)
		}
	}
	all := strings.Join(f.bodies, "\n")
	for i := range 40 {
		if !strings.Contains(all, fmt.Sprintf("] G%d ", i)) {
			t.Errorf("goal G%d is missing", i)
		}
	}
}
