package asset

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// parseDSLCases 也是 FuzzParseDSL 的种子语料.
var parseDSLCases = []struct {
	name      string
	query     string
	wantArgs  int
	wantSub   string
	wantError bool
}{
	{name: "empty", query: "  ", wantArgs: 0},
	{
		name:     "object_and_or_ports",
		query:    `service.protocol="http" && (http.body.title="login" || host.port="80,443")`,
		wantArgs: 4,
		wantSub:  "port IN ($3,$4)",
	},
	{
		name:     "tcp_and_udp_port",
		query:    `host.tcp_port="80,443" || host.udp_port=53`,
		wantArgs: 3,
		wantSub:  "(transport = 'tcp' AND port IN ($1,$2))",
	},
	{
		name:     "tcp_port_negation",
		query:    `host.tcp_port!=22`,
		wantArgs: 1,
		wantSub:  "(transport <> 'tcp' OR port IS DISTINCT FROM $1)",
	},
	{
		name:     "http_header_body_content_and_title",
		query:    `http.header="X-Powered-By" && (http.body.content="Whitelabel" || http.body.title="Admin")`,
		wantArgs: 3,
		wantSub:  "http_body ILIKE $2",
	},
	{
		name:     "ip_cidr_and_app_exact",
		query:    `host.ip=192.0.2.0/24 && service.app=="Spring Boot"`,
		wantArgs: 2,
		wantSub:  "ip <<= $1::cidr",
	},
	{
		name:     "glob_hostname_and_cert_san",
		query:    `host.hostname*="*.example.com" && cert.san*="*.corp.example.com"`,
		wantArgs: 2,
		wantSub:  "hostname ILIKE $1",
	},
	{
		name:     "tls_and_cert_fields",
		query:    `tls.version="1.3" && cert.serial="0x00ab:cd" && http.status_code="200,302" && asset.organization_id=7 && host.asn_name="Cloudflare"`,
		wantArgs: 6,
		wantSub:  "oh.organization_id IN ($5)",
	},
	{
		name:      "reject_dropped_product_and_version",
		query:     `service.product="nginx" || service.version*="1.2*"`,
		wantError: true,
	},
	{
		name:      "reject_dropped_tls_fingerprints",
		query:     `tls.jarm="abc"`,
		wantError: true,
	},
	{
		name:      "reject_legacy_flat_port",
		query:     `port=80`,
		wantError: true,
	},
	{
		name:      "reject_legacy_flat_header",
		query:     `header="nginx"`,
		wantError: true,
	},
	{
		name:      "reject_legacy_flat_title",
		query:     `title="login"`,
		wantError: true,
	},
	{
		name:      "reject_legacy_flat_body",
		query:     `body="wp-content"`,
		wantError: true,
	},
	{
		name:      "invalid_operator",
		query:     `host.port>=80`,
		wantError: true,
	},
	{
		name:      "unclosed_quote",
		query:     `http.body.title="admin`,
		wantError: true,
	},
	{
		name:      "bad_ip",
		query:     `host.ip=999.999.1.1`,
		wantError: true,
	},
}

func TestParseDSL(t *testing.T) {
	for _, tc := range parseDSLCases {
		t.Run(tc.name, func(t *testing.T) {
			clause, err := ParseDSL(tc.query)
			if tc.wantError {
				var inv InvalidError
				if err == nil || !errors.As(err, &inv) {
					t.Fatalf("expected InvalidError for %q, got %v", tc.query, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.query, err)
			}
			if tc.wantArgs == 0 {
				if clause != nil {
					t.Fatalf("expected nil clause, got %+v", clause)
				}
				return
			}
			if len(clause.Args) != tc.wantArgs {
				t.Fatalf("expected %d args, got %d (%v)", tc.wantArgs, len(clause.Args), clause.Args)
			}
			bound := Rebind(clause.SQL, 1)
			if tc.wantSub != "" && !strings.Contains(bound, tc.wantSub) {
				t.Fatalf("expected SQL %q to contain %q", bound, tc.wantSub)
			}
		})
	}
}

func TestExtractHTMLTitleAndObservationNormalize(t *testing.T) {
	obs := Observation{
		Port:     443,
		HTTPBody: "<!doctype html>\n<html><head><TITLE lang=\"en\">\n  GitLab &amp; Sign in \t</TITLE></head><body>ok</body></html>",
	}
	obs.Normalize()
	if obs.HTTPTitle != "GitLab & Sign in" {
		t.Fatalf("HTTPTitle = %q, want %q", obs.HTTPTitle, "GitLab & Sign in")
	}

	explicit := Observation{
		Port:      80,
		HTTPTitle: "Custom Title",
		HTTPBody:  "<title>Ignored</title>",
	}
	explicit.Normalize()
	if explicit.HTTPTitle != "Custom Title" {
		t.Fatalf("explicit HTTPTitle overwritten: got %q", explicit.HTTPTitle)
	}
}

// seedFingerprints 从迁移基线里取出内置指纹规则的 名字 -> DSL.
func seedFingerprints(t testing.TB) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "pgdb", "migrations", "*_init.sql"))
	if err != nil || len(files) != 1 {
		t.Fatalf("one migration baseline expected: %v %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	_, rows, _ := strings.Cut(string(raw), "INSERT INTO fingerprints (id, key, name, category, rule_dsl,")
	rows, _, _ = strings.Cut(rows, ";\n")
	re := regexp.MustCompile(`(?m)^\s*\(\d+, '([^']+)',\s*'([^']+)',\s*'([^']+)',\s*'((?:''|[^'])+)',\s*'`)
	matches := re.FindAllStringSubmatch(rows, -1)
	if len(matches) < 40 {
		t.Fatalf("expected >= 40 seed fingerprint rows, got %d", len(matches))
	}
	out := make(map[string]string, len(matches))
	for _, m := range matches {
		out[m[2]] = strings.ReplaceAll(m[4], "''", "'")
	}
	return out
}

func TestSeedFingerprintsCompileWithObjectDSL(t *testing.T) {
	for name, dsl := range seedFingerprints(t) {
		clause, err := ParseDSL(dsl)
		if err != nil {
			t.Errorf("seed fingerprint %q (%s) failed ParseDSL: %v", name, dsl, err)
			continue
		}
		if clause == nil || clause.SQL == "" {
			t.Errorf("seed fingerprint %q produced empty SQL clause", name)
		}
	}
}

func TestDSLUsesField(t *testing.T) {
	for q, want := range map[string]bool{
		`asset.organization_id=2`:                      true,
		`host.tcp_port=80 || ASSET.organization_id!=3`: true,
		`host.tcp_port=80 && http.title="x"`:           false,
		`nginx`:                                        false,
	} {
		if got := dslUsesField(q, "asset.organization_id"); got != want {
			t.Errorf("dslUsesField(%q) = %v, want %v", q, got, want)
		}
	}
}
