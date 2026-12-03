package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Bug 报告: 归类与必填段的校验, 同一个会话里标题相同的只记一条, 新的在前, 归档与恢复, 删除.
func TestBugReportsValidateDeduplicateListArchiveAndDelete(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	const session = 880088
	base := BugReport{SessionID: session, RootSessionID: session, WorkspaceID: 1, Role: "agent", Model: "m", Category: BugProduct,
		Title: "工具挂住", WhatHappened: "Bash 一直不返回", UserSaid: "用户没有评论, 由模型发现", Repro: "跑 sleep"}

	for _, bad := range []func(*BugReport){
		func(b *BugReport) { b.Category = "idea" },
		func(b *BugReport) { b.Repro = "  " },
		func(b *BugReport) { b.Title = strings.Repeat("长", MaxBugTitleChars+1) },
	} {
		b := base
		bad(&b)
		if _, _, err := st.CreateBugReport(ctx, b); !errors.Is(err, ErrBugReportInvalid) {
			t.Fatalf("不合法的报告: %v", err)
		}
	}

	first, created, err := st.CreateBugReport(ctx, base)
	if err != nil || !created || first.Reporter != ReporterModel {
		t.Fatalf("记下, 没写报告人的算模型报的: %+v %v %v", first, created, err)
	}
	again := base
	again.WhatHappened = "换了说法"
	dup, created, err := st.CreateBugReport(ctx, again)
	if err != nil || created || dup.ID != first.ID || dup.WhatHappened != base.WhatHappened {
		t.Fatalf("同一个会话里同一个标题只记一条, 返回已有的: %+v %v %v", dup, created, err)
	}
	other := base
	other.Title = "另一个问题"
	other.Evidence = "会话 #880088"
	second, created, err := st.CreateBugReport(ctx, other)
	if err != nil || !created {
		t.Fatalf("不同的标题另记一条: %v %v", created, err)
	}

	// 这个会话的报告: 先待处理的一栏, 再已归档的一栏, 各自新的在前
	mine := func() []BugReport {
		var out []BugReport
		for _, archived := range []bool{false, true} {
			list, err := st.BugReports(ctx, BugReportQuery{Archived: archived})
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range list {
				if b.SessionID == session {
					out = append(out, b)
				}
			}
		}
		return out
	}
	got := mine()
	if len(got) != 2 || got[0].ID != second.ID || got[1].ID != first.ID {
		t.Fatalf("新的在前: %+v", got)
	}
	ids := []int64{second.ID, first.ID}

	// 分页: 一页一条, 第二页是更早的那条
	if page, _ := st.BugReports(ctx, BugReportQuery{Limit: 1, Offset: 1}); len(page) != 1 || page[0].ID != first.ID {
		t.Fatalf("第二页是更早的一条: %+v", page)
	}

	// 归档的移到已归档一栏 (计数跟着变), 再归档保留原来的时间, 恢复后回到待处理
	open, archived, err := st.CountBugReports(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetBugReportArchived(ctx, second.ID, true); err != nil {
		t.Fatal(err)
	}
	if o, a, _ := st.CountBugReports(ctx); o != open-1 || a != archived+1 {
		t.Fatalf("归档后计数: 待处理 %d → %d, 已归档 %d → %d", open, o, archived, a)
	}
	got = mine()
	if len(got) != 2 || got[0].ID != first.ID || got[0].ArchivedAt != nil || got[1].ID != second.ID || got[1].ArchivedAt == nil {
		t.Fatalf("归档的在已归档一栏: %+v", got)
	}
	at := *got[1].ArchivedAt
	if err := st.SetBugReportArchived(ctx, second.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := mine(); !got[1].ArchivedAt.Equal(at) {
		t.Fatalf("再归档保留原来的时间: %v, 原来 %v", got[1].ArchivedAt, at)
	}
	if err := st.SetBugReportArchived(ctx, second.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := mine(); got[0].ID != second.ID || got[0].ArchivedAt != nil {
		t.Fatalf("恢复后回到待处理: %+v", got)
	}
	if err := st.SetBugReportArchived(ctx, -1, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的报告: %v", err)
	}

	for _, id := range ids {
		if err := st.DeleteBugReport(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DeleteBugReport(ctx, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删过的不存在: %v", err)
	}
}

// 用户反馈的报告只要求标题与经过 (经过就是用户的原话); 模型报的仍要求 user_said 与 repro; 报告人只认 model 与 user.
func TestUserBugReportsOnlyNeedATitleAndWhatHappened(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	const session = 880099
	user := BugReport{SessionID: session, RootSessionID: session, WorkspaceID: 1, Role: "agent", Reporter: ReporterUser, Category: BugBehavior,
		Title: "答非所问", WhatHappened: "问的是端口, 它在讲证书"}
	b, created, err := st.CreateBugReport(ctx, user)
	if err != nil || !created || b.Reporter != ReporterUser || b.UserSaid != "" || b.Repro != "" {
		t.Fatalf("用户反馈不要求原话与复现: %+v %v %v", b, created, err)
	}
	for _, bad := range []func(*BugReport){
		func(b *BugReport) { b.Reporter = "admin" },
		func(b *BugReport) { b.WhatHappened = " " },
		func(b *BugReport) { b.Reporter = ReporterModel; b.Title = "模型报的" },
	} {
		r := user
		bad(&r)
		if _, _, err := st.CreateBugReport(ctx, r); !errors.Is(err, ErrBugReportInvalid) {
			t.Fatalf("不合法的报告: %+v %v", r, err)
		}
	}
	if err := st.DeleteBugReport(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
}
