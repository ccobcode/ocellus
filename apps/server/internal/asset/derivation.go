package asset

import (
	"context"
	"strings"
	"time"
)

// Derivation 描述组织主机的入组织来路图 (一条成员记录对应一条 Entry).
type Derivation struct {
	Hosts   []DerivationHost  `json:"hosts"`
	Entries []DerivationEntry `json:"entries"`
}

type DerivationHost struct {
	ID     int64  `json:"id"`
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Assets int    `json:"assets"`
}

// DerivationEntry 记录主机入组织来源 (SourceHostID 为 0 表示直接登记) 及两主机间关联关系类型.
type DerivationEntry struct {
	OrganizationID int64     `json:"organization_id"`
	HostID         int64     `json:"host_id"`
	SourceHostID   int64     `json:"source_host_id,omitempty"`
	Relations      []string  `json:"relations"`
	CreatedAt      time.Time `json:"created_at"`
}

func (s *Service) Derivation(ctx context.Context, organizationID int64) (Derivation, error) {
	out := Derivation{Hosts: []DerivationHost{}, Entries: []DerivationEntry{}}
	rows, err := s.store.db.QueryContext(ctx, `
		SELECT oh.organization_id, oh.host_id, COALESCE(oh.source_host_id, 0), oh.created_at,
			COALESCE((SELECT string_agg(DISTINCT r.kind, ',' ORDER BY r.kind) FROM host_relations r
				WHERE (r.host_id = oh.source_host_id AND r.target_host_id = oh.host_id)
					OR (r.host_id = oh.host_id AND r.target_host_id = oh.source_host_id)), '')
		FROM organization_hosts oh
		WHERE $1 = 0 OR oh.organization_id = $1
		ORDER BY oh.created_at, oh.id`, organizationID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	ids := []int64{}
	seen := map[int64]bool{}
	note := func(id int64) {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for rows.Next() {
		var e DerivationEntry
		var relations string
		if err := rows.Scan(&e.OrganizationID, &e.HostID, &e.SourceHostID, &e.CreatedAt, &relations); err != nil {
			return out, err
		}
		e.Relations = []string{}
		if relations != "" {
			e.Relations = strings.Split(relations, ",")
		}
		note(e.HostID)
		note(e.SourceHostID)
		out.Entries = append(out.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	hosts, err := s.store.db.QueryContext(ctx, `
		SELECT h.id, h.key, h.kind, (SELECT count(*) FROM assets a WHERE a.host_id = h.id)
		FROM hosts h WHERE h.id = ANY($1) ORDER BY h.id`, ids)
	if err != nil {
		return out, err
	}
	defer hosts.Close()
	for hosts.Next() {
		var h DerivationHost
		if err := hosts.Scan(&h.ID, &h.Key, &h.Kind, &h.Assets); err != nil {
			return out, err
		}
		out.Hosts = append(out.Hosts, h)
	}
	return out, hosts.Err()
}
