package hook

import (
	"maps"
	"slices"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/journal"
)

// TopicOcellus 是 Ocellus 数据变更在 /api/v1/changes 上的广播主题。
const TopicOcellus = "ocellus"

// publish 按组织聚合已提交事务的变更实体种类并广播控制台事实（跳过动作类条目）；含 retagged > 0 时附加 asset。
func (d *Deliverer) publish(entries []journal.Committed) {
	byOrg := map[int64]map[string]bool{}
	for _, c := range entries {
		if c.Entry.Op.Action() {
			continue
		}
		kinds := byOrg[c.Entry.OrganizationID]
		if kinds == nil {
			kinds = map[string]bool{}
			byOrg[c.Entry.OrganizationID] = kinds
		}
		kinds[string(c.Entry.Kind)] = true
		if detailID(c.Entry.Detail, "retagged") > 0 {
			kinds[string(journal.KindAsset)] = true
		}
	}
	for _, org := range slices.Sorted(maps.Keys(byOrg)) {
		d.changes.Publish(rt.ChangeFact{Topic: TopicOcellus, Workspace: org, What: slices.Sorted(maps.Keys(byOrg[org]))})
	}
}

// NotificationChannelsChanged 广播通知渠道投递状态的变化，用于不经流水的发送结果。
func (d *Deliverer) NotificationChannelsChanged() {
	d.changes.Publish(rt.ChangeFact{Topic: TopicOcellus, What: []string{string(journal.KindNotificationChannel)}})
}

// BridgesChanged 广播指定组织（0 为全局）的网桥就绪变更事实，用于非落库隧道状态变化。
func (d *Deliverer) BridgesChanged(organizationID int64) {
	d.changes.Publish(rt.ChangeFact{Topic: TopicOcellus, Workspace: organizationID, What: []string{string(journal.KindBridge)}})
}
