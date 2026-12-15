package rule

import (
	"slices"
	"strconv"
	"testing"
)

func TestProbeSetEndToEnd(t *testing.T) {
	defaults := DefaultProbeRules()
	for _, r := range defaults {
		if err := ValidateProbeRule(r); err != nil {
			t.Fatalf("default rule %s invalid: %v", r.Key, err)
		}
	}
	ps := CompileProbeSet(defaults)
	if ps.Len() != len(defaults) {
		t.Fatalf("compiled %d rules, want %d", ps.Len(), len(defaults))
	}

	// 1. file_harvest: matches .env / config.yml within max_bytes, skips oversized & binary files
	if _, _, ok := ps.ShouldHarvestFile("/srv/app/.env.production", 4096); !ok {
		t.Fatal("expected .env.production to match harvest")
	}
	if _, _, ok := ps.ShouldHarvestFile("/srv/app/.env.production", 512<<10); ok {
		t.Fatal("expected >256KiB file to be skipped")
	}
	if _, _, ok := ps.ShouldHarvestFile("/srv/app/config.tar.gz", 1024); ok {
		t.Fatal("expected binary archive to be skipped by file_harvest")
	}

	// 2. file_secret: dotenv multi-prefix grouping + noise placeholder filtering
	dotenvContent := `
DB_HOST=127.0.0.1
DB_PORT=3306
DB_USER=app_rw
DB_PASS=S3cr3tMysql!99
DB_NAME=orders_prod

REDIS_URL=redis://:R3d1sP@ss!@172.18.0.4:6379/2
OSS_ACCESS_KEY_ID=LTAI5tRealLookingKey1234
OSS_ACCESS_KEY_SECRET=RealLookingAliyunSecretValue987654
OSS_REGION=cn-hangzhou

# Noise / placeholders that must be rejected
AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE
AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY
OPENAI_API_KEY=your_api_key
`
	resources := ps.ExtractSecrets("/srv/app/.env", SourceMethodConfigFile, dotenvContent)
	gotTypes := make([]string, 0, len(resources))
	for _, c := range resources {
		gotTypes = append(gotTypes, c.Kind+":"+c.Address+":"+c.Username)
	}
	for _, want := range []string{
		"mysql:127.0.0.1:3306:app_rw",
		"redis:172.18.0.4:6379:",
		"alibaba-cloud::LTAI5tRealLookingKey1234",
	} {
		if !slices.Contains(gotTypes, want) {
			t.Fatalf("missing extracted resource %q in %v", want, gotTypes)
		}
	}
	for _, c := range resources {
		if c.Kind == "aws" || c.Kind == "openai" {
			t.Fatalf("placeholder resource should have been filtered out: %+v", c)
		}
	}

	// 3. Spring YAML JDBC + Unix socket .my.cnf
	springYAML := `
spring:
  datasource:
    url: jdbc:postgresql://10.0.1.25:5432/billing
    username: billing_svc
    password: PgStrongPassword!1
`
	pgResources := ps.ExtractSecrets("/srv/app/application.yml", SourceMethodConfigFile, springYAML)
	if len(pgResources) != 1 || pgResources[0].Kind != "postgresql" || pgResources[0].Address != "10.0.1.25:5432" || pgResources[0].Extra["database"] != "billing" {
		t.Fatalf("unexpected Spring JDBC extraction: %+v", pgResources)
	}

	myCnf := "[client]\nsocket=/var/run/mysqld/mysqld.sock\nuser=root\npassword=LocalSockPass88\n"
	sockResources := ps.ExtractSecrets("/root/.my.cnf", SourceMethodConfigFile, myCnf)
	if len(sockResources) != 1 || sockResources[0].Address != "unix:///var/run/mysqld/mysqld.sock" {
		t.Fatalf("unexpected .my.cnf socket extraction: %+v", sockResources)
	}

	// 4. db_table: SQL LIKE pushdown + RE2 classification & system schema exclusion
	if len(ps.DBTableLikes()) == 0 {
		t.Fatal("expected non-empty SQL LIKE pushdown list")
	}
	if hit, ok := ps.MatchDBTable("public", "sys_admin_users", 1200, nil); !ok || hit.Category != "identity" {
		t.Fatalf("expected sys_admin_users to match identity, got %+v (%v)", hit, ok)
	}
	if _, ok := ps.MatchDBTable("information_schema", "user_privileges", 10, nil); ok {
		t.Fatal("system schema information_schema must be ignored")
	}
	// 列名匹配: 表名无辜但列名有料
	if hit, ok := ps.MatchDBTable("app", "t_ord", 5, []string{"id", "id_card_no"}); !ok || len(hit.MatchedColumns) == 0 {
		t.Fatalf("expected id_card_no column to match, got %+v (%v)", hit, ok)
	}

	// 5. bucket_object & host_config
	if hit, ok := ps.MatchBucketObject("corp-backups", "db/2026-prod.sql.gz", 1048576, ""); !ok || hit.Category != "database" {
		t.Fatalf("expected .sql.gz object hit, got %+v (%v)", hit, ok)
	}
	nginxConf := "server {\n  server_name api.corp.internal admin.corp.internal;\n  location / { proxy_pass http://10.0.2.15:8080/api; }\n}\n"
	hosts := ps.ExtractHostConfigs("/etc/nginx/conf.d/app.conf", nginxConf)
	if len(hosts) != 3 {
		t.Fatalf("expected 3 host config hits from nginx conf, got %+v", hosts)
	}
}

func TestHostFactVersionFlagIsPlainArguments(t *testing.T) {
	rule := func(flag string) ProbeRule {
		return ProbeRule{Key: "rt", Name: "rt", Kind: ProbeKindHostFact, Category: "runtime",
			Spec: []byte(`{"facts":[{"key":"x","command":"x","version_flag":` + strconv.Quote(flag) + `}]}`)}
	}
	if err := ValidateProbeRule(rule("-v --short")); err != nil {
		t.Fatalf("plain flags rejected: %v", err)
	}
	for _, bad := range []string{"--version; id", "$(id)", "-v | sh", "`id`"} {
		if err := ValidateProbeRule(rule(bad)); err == nil {
			t.Fatalf("version_flag %q accepted", bad)
		}
	}
}

func TestRegexOnlyDBTableRuleDisablesLikePushdown(t *testing.T) {
	regexOnly := ProbeRule{Key: "db-custom", Name: "custom", Kind: ProbeKindDBTable, Category: "other", Pattern: `(?i)^ledger_`}
	if likes := CompileProbeSet(DefaultProbeRules()).DBTableLikes(); len(likes) == 0 {
		t.Fatal("default rules should push LIKE filters down")
	}
	if likes := CompileProbeSet(append(DefaultProbeRules(), regexOnly)).DBTableLikes(); likes != nil {
		t.Fatalf("regex-only rule must disable pushdown, got %v", likes)
	}
}
