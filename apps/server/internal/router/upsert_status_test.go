package router

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

// 幂等的 POST (路径, 资产, 排除规则, 网络平面, 资源) 新建返回 201, 同一身份再提交返回 200 与同一条记录, 不新增行.
func TestIdempotentPostsAnswerCreatedThenOK(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "upsert-status")
	n := time.Now().UnixNano()
	scoped := fmt.Sprintf("?organization_id=%d", org.ID)
	cases := []struct {
		name string
		post string
		list string
		body map[string]any
	}{
		{"path", "/api/v1/paths", "/api/v1/paths" + scoped, map[string]any{
			"organization_id": org.ID, "url": fmt.Sprintf("https://upsert-%d.acme.test/api/ping", n), "method": "get",
		}},
		{"asset", "/api/v1/assets", "/api/v1/assets" + scoped, map[string]any{
			"organization_id": org.ID, "hostname": fmt.Sprintf("upsert-%d.acme.test", n), "port": 8443,
		}},
		{"exclusion", "/api/v1/exclusions", "/api/v1/exclusions" + scoped, map[string]any{
			"organization_id": org.ID, "pattern": fmt.Sprintf("upsert-%d.excluded.example", n),
		}},
		{"network", "/api/v1/networks", "/api/v1/networks" + scoped, map[string]any{
			"organization_id": org.ID, "slug": fmt.Sprintf("upsert-lan-%d", n), "cidr": "10.77.0.0/24",
		}},
		{"resource", "/api/v1/resources", "/api/v1/resources" + scoped, map[string]any{
			"organization_id": org.ID, "kind": "ssh", "address": fmt.Sprintf("upsert-%d.acme.test:22", n), "username": "ops", "password": "upsert-secret",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			total := func() int {
				var page httpx.Page[map[string]any]
				if code := e.do(t, "GET", c.list, nil, &page); code != http.StatusOK {
					t.Fatalf("GET %s = %d", c.list, code)
				}
				return page.Total
			}
			before := total()
			var first, second struct {
				ID int64 `json:"id"`
			}
			if code := e.do(t, "POST", c.post, c.body, &first); code != http.StatusCreated || first.ID == 0 {
				t.Fatalf("first POST %s = %d (id %d), want 201 with the new row", c.post, code, first.ID)
			}
			if got := total(); got != before+1 {
				t.Fatalf("%s rows after the first POST = %d, want %d", c.name, got, before+1)
			}
			if code := e.do(t, "POST", c.post, c.body, &second); code != http.StatusOK {
				t.Fatalf("second identical POST %s = %d, want 200", c.post, code)
			}
			if second.ID != first.ID {
				t.Fatalf("second POST %s returned row %d, want the existing row %d", c.post, second.ID, first.ID)
			}
			if got := total(); got != before+1 {
				t.Fatalf("%s rows after the second POST = %d, want unchanged %d", c.name, got, before+1)
			}
		})
	}
}

// 指纹录入的身份是 (会话, 指纹键): 操作员没有会话, 提交总是新增一条待审录入并返回 201.
func TestFingerprintIntakePostIsCreatedForAnOperator(t *testing.T) {
	e := newE2E(t)
	var intake struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	body := map[string]any{"name": fmt.Sprintf("Upsert Status %d", time.Now().UnixNano()), "rationale": "seen on two hosts"}
	if code := e.do(t, "POST", "/api/v1/fingerprints/intakes", body, &intake); code != http.StatusCreated || intake.ID == 0 || intake.Status != "pending" {
		t.Fatalf("POST /api/v1/fingerprints/intakes = %d %+v, want 201 with a pending intake", code, intake)
	}
}
