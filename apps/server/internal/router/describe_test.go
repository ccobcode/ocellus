package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
)

type fakeCompleter struct {
	got   []rt.Completion
	reply string
	err   error
}

func (f *fakeCompleter) Complete(_ context.Context, c rt.Completion) (string, error) {
	f.got = append(f.got, c)
	return f.reply, f.err
}

func errorKeyOf(t *testing.T, body string) string {
	t.Helper()
	var env struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("decode error envelope: %v (%s)", err, body)
	}
	return env.Key
}

// 组织说明草稿: 模型看到组织名与登记的主机, 用量记在该组织的工作空间名下; 回复收成一行去掉引号后返回, 组织本身不改.
func TestOrganizationDescribeDraftsWithoutSaving(t *testing.T) {
	fake := &fakeCompleter{reply: "  \u201cAcme Corp runs its storefront\n and API on acme.test.\u201d \n"}
	e := newE2EWith(t, e2eOptions{deps: func(d *Deps) { d.Completer = fake }})
	org := e.org(t, "describe")
	host := fmt.Sprintf("shop-%d.acme.test", time.Now().UnixNano())
	if _, err := e.admit(org.ID, 0, host); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Description string `json:"description"`
	}
	path := fmt.Sprintf("/api/v1/organizations/%d/describe", org.ID)
	if code := e.do(t, "POST", path, nil, &out); code != http.StatusOK {
		t.Fatalf("POST %s = %d", path, code)
	}
	if out.Description != "Acme Corp runs its storefront and API on acme.test." {
		t.Fatalf("description = %q", out.Description)
	}
	if len(fake.got) != 1 {
		t.Fatalf("model calls = %d", len(fake.got))
	}
	c := fake.got[0]
	if c.WorkspaceID != org.ID || c.Role != describeRole || c.Kind != describeKind || !strings.Contains(c.System, "English") ||
		!strings.Contains(c.Prompt, org.Name) || !strings.Contains(c.Prompt, host) {
		t.Fatalf("completion = %+v", c)
	}
	var after struct {
		Description string `json:"description"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/organizations/%d", org.ID), nil, &after); code != http.StatusOK || after.Description != "" {
		t.Fatalf("organization after a draft = %d %q, want it unchanged", code, after.Description)
	}
}

// 交给模型的只有识别组织的依据 (名称, 主机的键, 去重后的站点标题): 数量, 登记进度与技术栈随时在变, 不进说明, 也不交给模型.
func TestDescribeFactsCarryOnlyEvidenceOfIdentity(t *testing.T) {
	if got := describeFacts("Acme", nil, nil); got != "Organization name: Acme\n" {
		t.Fatalf("an organization with nothing registered: %q", got)
	}
	hosts := []asset.HostRow{{Host: asset.Host{Key: "acme.test"}}, {Host: asset.Host{Key: "203.0.113.5"}}}
	assets := []asset.AssetRow{
		{Asset: asset.Asset{HTTPTitle: "Acme Shop", Technologies: []string{"nginx"}}},
		{Asset: asset.Asset{HTTPTitle: " Acme Shop "}},
		{Asset: asset.Asset{Technologies: []string{"OpenSSH"}}},
	}
	want := "Organization name: Acme\nDomains and addresses: acme.test, 203.0.113.5\nSite titles: Acme Shop\n"
	if got := describeFacts("Acme", hosts, assets); got != want {
		t.Fatalf("facts = %q, want %q", got, want)
	}
}

// 没有模型时回答 503 model.notConfigured, 模型出错或回复为空时回答 502 organization.describeFailed, 组织不存在时 404.
func TestOrganizationDescribeFailures(t *testing.T) {
	fake := &fakeCompleter{}
	e := newE2EWith(t, e2eOptions{deps: func(d *Deps) { d.Completer = fake }})
	org := e.org(t, "describe-fail")
	path := fmt.Sprintf("/api/v1/organizations/%d/describe", org.ID)
	for _, c := range []struct {
		name   string
		reply  string
		err    error
		status int
		key    string
	}{
		{"no model", "", fmt.Errorf("%w: no provider", rt.ErrNoModel), http.StatusServiceUnavailable, "model.notConfigured"},
		{"model error", "", errors.New("upstream 500"), http.StatusBadGateway, "organization.describeFailed"},
		{"empty reply", " \n ", nil, http.StatusBadGateway, "organization.describeFailed"},
	} {
		fake.reply, fake.err = c.reply, c.err
		code, body := e.doRaw(t, "POST", path, nil, nil)
		if code != c.status || errorKeyOf(t, body) != c.key {
			t.Fatalf("%s: %d %s, want %d %s", c.name, code, body, c.status, c.key)
		}
	}
	if code := e.do(t, "POST", "/api/v1/organizations/999999999/describe", nil, nil); code != http.StatusNotFound {
		t.Fatalf("unknown organization = %d, want 404", code)
	}
	bare := newE2E(t)
	code, body := bare.doRaw(t, "POST", fmt.Sprintf("/api/v1/organizations/%d/describe", bare.org(t, "describe-bare").ID), nil, nil)
	if code != http.StatusServiceUnavailable || errorKeyOf(t, body) != "model.notConfigured" {
		t.Fatalf("without a completer: %d %s", code, body)
	}
}
