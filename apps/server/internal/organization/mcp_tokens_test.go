package organization

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/journal"
)

// MCP 令牌只认得它所属的组织：明文只在新建时给出，库里是哈希；改动过的、已删的与随组织删除的令牌都不再认得。
func TestMCPTokensAuthenticateTheirOrganization(t *testing.T) {
	svc, w, db := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("McpToken"), "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Create(ctx, admin, uniqueName("McpTokenOther"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, other.ID) })

	item, token, err := svc.CreateMCPToken(ctx, admin, org.ID, " laptop ")
	if err != nil || item.Name != "laptop" || item.OrganizationID != org.ID || !strings.HasPrefix(token, mcpTokenPrefix) {
		t.Fatalf("create = %+v, %q, %v", item, token, err)
	}
	var hash string
	if err := db.QueryRowContext(ctx, `SELECT token_hash FROM mcp_tokens WHERE id = $1`, item.ID).Scan(&hash); err != nil || strings.Contains(token, hash) {
		t.Fatalf("stored hash = %q, %v; the secret must not be stored", hash, err)
	}
	if got, err := svc.AuthenticateMCPToken(ctx, token); err != nil || got.ID != item.ID || got.OrganizationID != org.ID {
		t.Fatalf("authenticate = %+v, %v; want %+v", got, err, item)
	}
	for _, bad := range []string{"", "ocm_", token[:len(token)-1], token + "0", strings.Replace(token, "ocm_", "ocn_", 1), "ocm_0_" + strings.Repeat("0", 64)} {
		if _, err := svc.AuthenticateMCPToken(ctx, bad); !errors.Is(err, errBadMCPToken) {
			t.Fatalf("authenticate %q = %v, want it refused", bad, err)
		}
	}

	page, err := svc.ListMCPTokens(ctx, org.ID, 50, 0)
	if err != nil || page.Total != 1 || page.Items[0].ID != item.ID {
		t.Fatalf("list = %+v, %v", page, err)
	}
	var missing NotFoundError
	if err := svc.DeleteMCPToken(ctx, admin, other.ID, item.ID); !errors.As(err, &missing) {
		t.Fatalf("delete through another organization = %v, want not found", err)
	}
	if err := svc.DeleteMCPToken(ctx, admin, org.ID, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateMCPToken(ctx, token); !errors.Is(err, errBadMCPToken) {
		t.Fatalf("a deleted token still authenticates: %v", err)
	}
	log := entries(t, w, journal.KindMCPToken, item.ID)
	if len(log) != 2 || log[0].Entry.Op != journal.OpCreated || log[1].Entry.Op != journal.OpDeleted || log[1].Entry.OrganizationID != org.ID {
		t.Fatalf("journal = %+v", log)
	}

	_, token, err = svc.CreateMCPToken(ctx, admin, org.ID, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, admin, org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AuthenticateMCPToken(ctx, token); !errors.Is(err, errBadMCPToken) {
		t.Fatalf("the token outlived its organization: %v", err)
	}
	if _, _, err := svc.CreateMCPToken(ctx, admin, org.ID, "late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("create for a deleted organization = %v", err)
	}
	var invalid InvalidError
	for _, name := range []string{"  ", strings.Repeat("长", maxMCPTokenName+1)} {
		if _, _, err := svc.CreateMCPToken(ctx, admin, other.ID, name); !errors.As(err, &invalid) {
			t.Fatalf("create named %q = %v, want invalid", name, err)
		}
	}
}
