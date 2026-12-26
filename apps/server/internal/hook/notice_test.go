package hook

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/notification"
)

func TestFindingEventsReadTheJournal(t *testing.T) {
	status := func(from, to string) journal.Entry {
		return journal.Entry{Kind: journal.KindFinding, Op: journal.OpStatusChanged, Detail: map[string]any{"from": from, "to": to}}
	}
	for name, c := range map[string]struct {
		entry journal.Entry
		want  []notification.FindingEvent
	}{
		"created":            {journal.Entry{Op: journal.OpCreated}, []notification.FindingEvent{notification.FindingConfirmed}},
		"severity raised":    {journal.Entry{Op: journal.OpUpdated, Detail: map[string]any{"fields": []any{"severity", "title"}}}, []notification.FindingEvent{notification.FindingConfirmed}},
		"title edited":       {journal.Entry{Op: journal.OpUpdated, Detail: map[string]any{"fields": []any{"title"}}}, nil},
		"confirmed":          {status("draft", "confirmed"), []notification.FindingEvent{notification.FindingConfirmed}},
		"fixed":              {status("confirmed", "fixed"), []notification.FindingEvent{notification.FindingFixed}},
		"reopened":           {status("fixed", "confirmed"), []notification.FindingEvent{notification.FindingReopened}},
		"refuted":            {status("draft", "false_positive"), nil},
		"confirmation taken": {status("confirmed", "draft"), nil},
	} {
		if got := findingEvents(c.entry); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

// noticeWorld 为 NoticeWatch 的测试替身：组织、黑板回答与通知领域收到的调用。
type noticeWorld struct {
	wanted  map[string]bool
	names   map[int64]string
	busy    []int64
	jobs    map[int64]int64
	boards  map[int64]map[string]string // 组织 -> 路径 -> items JSON
	broken  bool
	stopped []notification.Work

	asked    []string
	goals    []string
	observed [][]int64
	closed   []string
	reports  []*notification.Report
	forgot   int
}

func (w *noticeWorld) Wanted(context.Context) (map[string]bool, error) { return w.wanted, nil }

func (w *noticeWorld) NotifyGoal(_ context.Context, org int64, name string, g notification.Goal) error {
	w.goals = append(w.goals, fmt.Sprintf("%d %s %s: %s", org, name, g.Code, g.Conclusion))
	return nil
}

func (w *noticeWorld) ObserveWork(_ context.Context, working []int64) ([]notification.Work, error) {
	w.observed = append(w.observed, working)
	return w.stopped, nil
}

func (w *noticeWorld) CloseWork(_ context.Context, work notification.Work, name string, r *notification.Report) error {
	w.closed = append(w.closed, fmt.Sprintf("%d %s", work.OrganizationID, name))
	w.reports = append(w.reports, r)
	return nil
}

func (w *noticeWorld) ForgetWork(context.Context) error { w.forgot++; return nil }

func (w *noticeWorld) WorkspaceIDs(context.Context) ([]int64, error) {
	var ids []int64
	for id := range w.names {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

func (w *noticeWorld) Names(_ context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for _, id := range ids {
		if name, ok := w.names[id]; ok {
			out[id] = name
		}
	}
	return out, nil
}

func (w *noticeWorld) WorkingWorkspaces(context.Context) ([]int64, error) { return w.busy, nil }

func (w *noticeWorld) RunningByOrganization(context.Context) (map[int64]int64, error) {
	return w.jobs, nil
}

func (w *noticeWorld) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.RequestURI(), "/plugins/motive/workspaces/")
	w.asked = append(w.asked, path)
	if w.broken {
		http.Error(rw, "the board is busy", http.StatusInternalServerError)
		return
	}
	var org int64
	var rest string
	if _, err := fmt.Sscanf(path, "%d/%s", &org, &rest); err != nil || w.boards[org] == nil {
		http.NotFound(rw, r)
		return
	}
	fmt.Fprintf(rw, `{"code":200,"data":{"items":[%s]}}`, w.boards[org][rest])
}

func (w *noticeWorld) watch() *NoticeWatch {
	return NewNoticeWatch(NoticePorts{Notifications: w, Organizations: w, Surveys: w, Probes: w, Workspaces: w,
		Plugins: func() http.Handler { return w }, Changes: rt.NewChangesHub()})
}

func (w *noticeWorld) pass(t *testing.T, n *NoticeWatch) {
	t.Helper()
	w.asked = nil
	if err := n.pass(context.Background()); err != nil {
		t.Fatal(err)
	}
}

const metGoals = "goals?status=met&limit=50"

func TestNoticeWatchReadsGoalsOnlyWhereTheBoardMoved(t *testing.T) {
	w := &noticeWorld{wanted: map[string]bool{notification.EventGoalMet: true}, names: map[int64]string{1: "Acme", 2: "Globex"},
		boards: map[int64]map[string]string{
			1: {metGoals: `{"id":"g1","code":"G-1","title":"Map the edge","status":"met","finish_summary":"Three hosts face the internet"}`},
			2: {metGoals: `{"id":"g2","code":"G-1","title":"Check SSH","status":"met","closed_reason":"No weak keys"}`},
		}}
	n := w.watch()
	w.pass(t, n)
	if want := []string{"1 Acme G-1: Three hosts face the internet", "2 Globex G-1: No weak keys"}; !reflect.DeepEqual(w.goals, want) {
		t.Fatalf("the first pass reads every organization: got %v, want %v", w.goals, want)
	}
	if w.forgot != 1 || len(w.observed) != 0 {
		t.Fatalf("work nobody wants to hear about is not followed: forgot %d, observed %v", w.forgot, w.observed)
	}
	w.pass(t, n)
	if len(w.asked) != 0 {
		t.Fatalf("a quiet board is not read again, got %v", w.asked)
	}
	n.changed[2] = true
	n.changed[9] = true
	w.pass(t, n)
	if want := []string{"2/" + metGoals}; !slices.Equal(w.asked, want) {
		t.Fatalf("only the board that moved is read: got %v, want %v", w.asked, want)
	}

	w.broken = true
	n.changed[1] = true
	if err := n.pass(context.Background()); err == nil {
		t.Fatal("a board that cannot be read is reported")
	}
	w.broken = false
	w.pass(t, n)
	if want := []string{"1/" + metGoals}; !slices.Equal(w.asked, want) {
		t.Fatalf("a failed read is retried: got %v, want %v", w.asked, want)
	}

	w.wanted = map[string]bool{}
	n.changed[1] = true
	w.pass(t, n)
	if len(w.asked) != 0 || len(n.changed) != 0 {
		t.Fatalf("nobody wants goals: asked %v, pending %v", w.asked, n.changed)
	}
}

func TestNoticeWatchReportsStoppedWork(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	work := notification.Work{OrganizationID: 1, StartedAt: started, IdleAt: time.Now().Add(-3 * time.Minute)}
	at := func(d time.Duration) string { return started.Add(d).Format(time.RFC3339Nano) }
	w := &noticeWorld{wanted: map[string]bool{notification.EventWorkStopped: true}, names: map[int64]string{1: "Acme", 2: "Globex"},
		busy: []int64{2, 2147483647}, jobs: map[int64]int64{1: 3}, stopped: []notification.Work{work},
		boards: map[int64]map[string]string{1: {
			"goals": `{"id":"g1","code":"G-1","title":"Map the edge","status":"open","updated_at":"` + at(-24*time.Hour) + `"}`,
			"tasks": `{"code":"T-1","title":"Sweep","status":"done","dispatch_status":"failed","updated_at":"` + at(-24*time.Hour) + `","ended_at":"` + at(time.Minute) + `"}`,
		}}}
	n := w.watch()
	w.pass(t, n)
	if want := [][]int64{{1, 2}}; !reflect.DeepEqual(w.observed, want) {
		t.Fatalf("sessions and jobs both count as work, the rule lab does not: got %v, want %v", w.observed, want)
	}
	if want := []string{"1 Acme"}; !slices.Equal(w.closed, want) || w.reports[0] == nil {
		t.Fatalf("got %v with %v", w.closed, w.reports)
	}
	r := w.reports[0]
	if len(r.Goals) != 1 || r.Goals[0].Status != "open" || len(r.Tasks) != 1 || r.Tasks[0].Status != "failed" {
		t.Fatalf("the report carries every goal and task with its latest status, got %+v", r)
	}

	// 只聊了几句：目标与任务都没有动过
	w.closed, w.reports = nil, nil
	w.boards[1]["tasks"] = `{"code":"T-1","title":"Sweep","status":"done","updated_at":"` + at(-24*time.Hour) + `"}`
	w.pass(t, n)
	if len(w.closed) != 1 || w.reports[0] != nil {
		t.Fatalf("work that moved no goal or task closes without a report, got %v %v", w.closed, w.reports)
	}

	// 黑板暂时读不到时留待下次，久读不到才放弃
	w.closed, w.reports, w.broken = nil, nil, true
	if err := n.pass(context.Background()); err == nil || len(w.closed) != 0 {
		t.Fatalf("an unreadable board keeps the work open: err %v, closed %v", err, w.closed)
	}
	w.stopped[0].IdleAt = time.Now().Add(-2 * workGiveUp)
	if err := n.pass(context.Background()); err == nil || len(w.closed) != 1 || w.reports[0] != nil {
		t.Fatalf("a board that stays unreadable is given up on: err %v, closed %v", err, w.closed)
	}
}

func TestNoticeWatchClosesWorkWithoutMotive(t *testing.T) {
	w := &noticeWorld{wanted: map[string]bool{notification.EventWorkStopped: true}, names: map[int64]string{1: "Acme"},
		stopped: []notification.Work{{OrganizationID: 1, StartedAt: time.Now().Add(-time.Hour), IdleAt: time.Now().Add(-3 * time.Minute)}}}
	n := w.watch()
	n.p.Plugins = func() http.Handler { return nil }
	w.pass(t, n)
	if len(w.closed) != 1 || w.reports[0] != nil {
		t.Fatalf("got %v %v", w.closed, w.reports)
	}
}
