package wiring

import (
	"context"
	"errors"

	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/notification"
)

// findingNotices 以漏洞现值（含组织名与关联资产、主机）通知一次变化；漏洞已删除，或待通知 "确认" 时仍是草稿或已了结，则不通知。
type findingNotices struct{ s *Services }

func (n findingNotices) FindingChanged(ctx context.Context, c notification.FindingChange) error {
	f, err := n.s.Findings.Get(ctx, 0, c.FindingID)
	if errors.Is(err, finding.ErrNotFound) ||
		err == nil && c.What == notification.FindingConfirmed && (f.Status == "draft" || !finding.Open(f.Status)) {
		return nil
	}
	if err != nil {
		return err
	}
	views, err := n.s.FindingViews(ctx, []finding.Finding{f})
	if err != nil {
		return err
	}
	names, err := n.s.Organizations.Names(ctx, []int64{f.OrganizationID})
	if err != nil {
		return err
	}
	var targets []string
	for _, a := range views[0].Assets {
		targets = append(targets, a.Label)
	}
	for _, h := range views[0].Hosts {
		targets = append(targets, h.Key)
	}
	return n.s.Notifications.NotifyFinding(ctx, c, notification.Finding{
		ID: f.ID, OrganizationID: f.OrganizationID, Organization: names[f.OrganizationID], Key: f.Key, Title: f.Title,
		Severity: f.Severity, Status: f.Status, Summary: f.Summary, Targets: targets, CreatedAt: f.CreatedAt,
	})
}
