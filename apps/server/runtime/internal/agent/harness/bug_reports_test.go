package harness

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 每个 Role 都带着 BugReportCreate (不看声明的工具集): 报告带上会话的归属与实际的模型; 同一个会话里同一个标题只记一条; 必填段为空报错, 这一轮照常继续.
func TestAnySessionCanFileABugReport(t *testing.T) {
	db := openDB(t)
	report := `{"category":"behavior","title":"已定论的问题又被当成新警告","what_happened":"定论之后又把同一侧面的事实当补充警告抛出",` +
		`"user_said":"你为什么要拿一个已经被发现并且已经定论了的问题作为一个新的补充警告?","repro":"排查达成共识后的下一条回答","cause":"求全倾向"}`
	var offered atomic.Bool
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		for _, tl := range req.Tools {
			if tl.Name == "BugReportCreate" {
				offered.Store(true)
			}
		}
		switch step {
		case 0:
			return call("b1", "BugReportCreate", report), nil
		case 1:
			return call("b2", "BugReportCreate", report), nil
		case 2:
			return call("b3", "BugReportCreate", `{"category":"behavior","title":"另一个","what_happened":" ","user_said":"u","repro":"r"}`), nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("reader", "Read"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "reader", Input: "go"})
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "natural" {
		t.Fatalf("报告不影响这一轮: %+v", got)
	}
	if !offered.Load() {
		t.Fatal("没有声明它的 Role 也带着 BugReportCreate")
	}

	all, err := e.h.BugReports(ctx, BugReportQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var mine []BugReport
	for _, b := range all {
		if b.SessionID == s.ID {
			mine = append(mine, b)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("同一个标题只记一条, 不合法的不记: %+v", mine)
	}
	b := mine[0]
	if b.Role != "reader" || b.WorkspaceID != 1 || b.RootSessionID != s.ID || b.Model != "fake" || b.Category != "behavior" ||
		!strings.Contains(b.UserSaid, "已经定论") || b.Cause != "求全倾向" || b.Evidence != "" {
		t.Fatalf("归属, 模型与各段: %+v", b)
	}

	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	var results string
	for _, msg := range msgs {
		results += string(msg.Parts)
	}
	if !strings.Contains(results, "already recorded") || !strings.Contains(results, "what_happened is empty") {
		t.Fatalf("重复的告诉它已经记过, 不合法的报错: %s", results)
	}

	if err := e.h.DeleteBugReport(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.h.DeleteBugReport(ctx, b.ID); err != ErrNotFound {
		t.Fatalf("删过的不存在: %v", err)
	}
}

// 用户在会话里随时反馈: 进行中的轮照常跑完, 反馈不进对话; 报告带上会话的归属, 实际的模型与反馈时会话的状态和消息数;
// 只要求标题与经过; 同一个会话里同一个标题只记一条 (和模型报的也不重复); 会话不存在报 ErrNotFound.
func TestUserCanReportABugAnyTimeWithoutTouchingTheConversation(t *testing.T) {
	db := openDB(t)
	entered, release := make(chan struct{}), make(chan struct{})
	m := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			close(entered)
			<-release // 这一轮卡在模型调用里, 期间用户反馈
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("reader", "Read"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 7, Role: "reader", Input: "go"})
	<-entered

	in := UserBugReport{Category: "behavior", Title: "  答非所问  ", WhatHappened: "问的是部署, 它在讲测试"}
	b, created, err := e.h.ReportBug(ctx, s.ID, in)
	if err != nil || !created {
		t.Fatalf("运行中也能反馈: %v %v", created, err)
	}
	if b.Reporter != "user" || b.SessionID != s.ID || b.RootSessionID != s.ID || b.WorkspaceID != 7 || b.Role != "reader" ||
		b.Model != "fake" || b.Title != "答非所问" || b.UserSaid != "" || b.Repro != "" ||
		!strings.Contains(b.Evidence, "status running") || !strings.Contains(b.Evidence, "messages 1") {
		t.Fatalf("归属, 模型, 报告人与线索: %+v", b)
	}

	close(release)
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "natural" {
		t.Fatalf("反馈不打断这一轮: %+v", got)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	for _, msg := range msgs {
		if strings.Contains(string(msg.Parts), "答非所问") {
			t.Fatalf("反馈不进对话: %s", msg.Parts)
		}
	}

	again, created, err := e.h.ReportBug(ctx, s.ID, UserBugReport{Category: "product", Title: "答非所问", WhatHappened: "换个说法"})
	if err != nil || created || again.ID != b.ID {
		t.Fatalf("同一个标题只记一条, 返回已有的: %+v %v %v", again, created, err)
	}
	later, created, err := e.h.ReportBug(ctx, s.ID, UserBugReport{Category: "product", Title: "Bash 卡住", WhatHappened: "w", Repro: "跑 sleep"})
	if err != nil || !created || later.Repro != "跑 sleep" || !strings.Contains(later.Evidence, "last round ended natural") {
		t.Fatalf("停下之后也能反馈, 线索带上结束原因: %+v %v %v", later, created, err)
	}

	if _, _, err := e.h.ReportBug(ctx, s.ID, UserBugReport{Category: "behavior", Title: "空的", WhatHappened: " "}); !errors.Is(err, ErrBugReportInvalid) {
		t.Fatalf("经过不能为空: %v", err)
	}
	if _, _, err := e.h.ReportBug(ctx, s.ID, UserBugReport{Category: "idea", Title: "t", WhatHappened: "w"}); !errors.Is(err, ErrBugReportInvalid) {
		t.Fatalf("归类不认识: %v", err)
	}
	if _, _, err := e.h.ReportBug(ctx, 999999, in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}
}
