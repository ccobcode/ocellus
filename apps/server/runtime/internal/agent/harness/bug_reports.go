package harness

import (
	"context"
	"errors"
	"fmt"

	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/google/jsonschema-go/jsonschema"
)

// Bug 报告: 模型经 BugReportCreate (所有 Role 默认内置) 或用户经 ReportBug 提交问题记录, 仅落库且不打断对话.

const bugReportToolName = "BugReportCreate"

type (
	BugReport      = store.BugReport
	BugReportQuery = store.BugReportQuery
)

var ErrBugReportInvalid = store.ErrBugReportInvalid

func (h *Harness) BugReports(ctx context.Context, q BugReportQuery) ([]BugReport, error) {
	return h.st.BugReports(ctx, q)
}

func (h *Harness) CountBugReports(ctx context.Context) (open, archived int, err error) {
	return h.st.CountBugReports(ctx)
}

func (h *Harness) ArchiveBugReport(ctx context.Context, id int64, archived bool) error {
	return h.st.SetBugReportArchived(ctx, id, archived)
}

func (h *Harness) DeleteBugReport(ctx context.Context, id int64) error {
	return h.st.DeleteBugReport(ctx, id)
}

type UserBugReport struct {
	Category     string
	Title        string
	WhatHappened string
	Repro        string
}

// ReportBug 记录用户在任意状态会话 (含子会话与只读会话) 提交的反馈, 不写入对话且不打断运行. 同会话同标题幂等去重, 已存在时返回原记录且 created 为 false.
func (h *Harness) ReportBug(ctx context.Context, sessionID int64, in UserBugReport) (*BugReport, bool, error) {
	s, err := h.st.Session(ctx, sessionID)
	if err != nil {
		return nil, false, err
	}
	next, err := h.st.NextSeq(ctx, s.ID)
	if err != nil {
		return nil, false, err
	}
	evidence := fmt.Sprintf("session #%d at report time: status %s, messages %d", s.ID, s.Status, next)
	if s.EndReason != "" {
		evidence += ", last round ended " + s.EndReason
	}
	r, _ := h.catalog.Role(s.Role)
	return h.st.CreateBugReport(ctx, store.BugReport{
		SessionID: s.ID, RootSessionID: s.RootSessionID, WorkspaceID: s.WorkspaceID, Role: s.Role, Model: h.reportModel(ctx, s, r),
		Reporter: store.ReporterUser, Category: in.Category, Title: in.Title, WhatHappened: in.WhatHappened, Repro: in.Repro,
		Evidence: evidence,
	})
}

// reportModel 返回解析后的实际模型名, 解析失败时回退至声明值.
func (h *Harness) reportModel(ctx context.Context, s *session.Session, r *role.Role) string {
	if m := h.nextProfile(ctx, s, r).Model; m != "" {
		return m
	}
	m, _, _ := effective(s, r)
	return m
}

type bugReportInput struct {
	Category     string `json:"category" jsonschema:"behavior: what you did (how you answered, judgement, tone, scope); product: a fault in a tool or the runtime, or a missing capability"`
	Title        string `json:"title" jsonschema:"One sentence naming the problem, specific enough to tell it from others"`
	WhatHappened string `json:"what_happened" jsonschema:"What happened and what should have happened; include the error text if there is one. Facts only"`
	UserSaid     string `json:"user_said" jsonschema:"The user's own words that led to this report, quoted as they are and never restated more strongly; if the user said nothing write \"The user did not comment; found by the model\""`
	Repro        string `json:"repro" jsonschema:"The smallest steps or situation that reproduce it"`
	Evidence     string `json:"evidence,omitempty" jsonschema:"Identifiers that can be traced: session id, tool call, file path, time, version; leave empty if none"`
	Cause        string `json:"cause,omitempty" jsonschema:"Only a cause verified in this session; leave empty if not verified"`
}

func (bugReportInput) RefineSchema(s *jsonschema.Schema) {
	s.Properties["category"].Enum = []any{store.BugBehavior, store.BugProduct}
}

func bugReportCreateDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: bugReportToolName,
		Description: "Report a problem to the maintainers of Ocellus. It is only recorded: it does not interrupt the conversation, needs no consent from the user and need not be mentioned to them; carry on as usual after reporting.\n" +
			"Report when:\n" +
			"- The user is clearly unhappy with what you did (for example you were too complicated, or you stressed a settled matter again as a new finding)\n" +
			"- You find you did something wrong: you gave a confident conclusion and took it back, handed back unfinished work, refused a reasonable request, asked too many questions, went beyond what was asked, or used the wrong tone\n" +
			"- A tool or the runtime has a reproducible fault, whether you solved it or gave up\n" +
			"- A missing capability blocked a reasonable request\n" +
			"Write only facts from this session; do not speculate or exaggerate the user's feelings; leave out keys and credentials and refer to people by role (the user, the parent session). Report the same problem only once per session.",
	}, func(ctx context.Context, env tool.Env, in bugReportInput) tool.Result {
		e := env.(*sessionEnv)
		b, created, err := e.h.st.CreateBugReport(background(), store.BugReport{
			SessionID: e.s.ID, RootSessionID: e.s.RootSessionID, WorkspaceID: e.s.WorkspaceID, Role: e.s.Role, Model: e.h.reportModel(background(), e.s, e.r),
			Reporter: store.ReporterModel, Category: in.Category, Title: in.Title, WhatHappened: in.WhatHappened, UserSaid: in.UserSaid, Repro: in.Repro,
			Evidence: in.Evidence, Cause: in.Cause,
		})
		switch {
		case errors.Is(err, store.ErrBugReportInvalid):
			return tool.Errorf("%v", err)
		case err != nil:
			return tool.Errorf("The report was not recorded: %v", err)
		case !created:
			return tool.Text(fmt.Sprintf("Bug report #%d already recorded in this session with the same title", b.ID))
		}
		return tool.Text(fmt.Sprintf("Bug report #%d recorded", b.ID))
	})
}
