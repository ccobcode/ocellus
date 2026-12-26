package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// tableOwners 锁定 PostgreSQL 每一张业务表的唯一写入与直查归属包（与 @docs/internals/database.md 一致）。
var tableOwners = map[string]string{
	"organizations":           "internal/organization",
	"certificates":            "internal/asset",
	"networks":                "internal/asset",
	"hosts":                   "internal/asset",
	"host_networks":           "internal/asset",
	"host_relations":          "internal/asset",
	"organization_hosts":      "internal/asset",
	"endpoints":               "internal/asset",
	"sites":                   "internal/asset",
	"site_ips":                "internal/asset",
	"paths":                   "internal/asset",
	"fingerprints":            "internal/asset",
	"fingerprint_intakes":     "internal/asset",
	"resources":               "internal/resource",
	"findings":                "internal/finding",
	"surveys":                 "internal/survey",
	"nodes":                   "internal/node",
	"node_tasks":              "internal/survey",
	"survey_node_tasks":       "internal/survey",
	"survey_derivation":       "internal/survey",
	"exclusions":              "internal/organization",
	"mcp_tokens":              "internal/organization",
	"probes":                  "internal/probe",
	"probe_rules":             "internal/probe",
	"probe_settings":          "internal/probe",
	"bridges":                 "internal/bridge",
	"resource_routes":         "internal/bridge",
	"expkit_intakes":          "internal/expkit",
	"browser_sessions":        "internal/browser",
	"browser_session_states":  "internal/browser",
	"notification_channels":   "internal/notification",
	"notification_deliveries": "internal/notification",
	"notification_work":       "internal/notification",
	"journal":                 "internal/journal",
	"journal_deliveries":      "internal/journal",
}

var viewOwners = map[string]string{
	"assets":          "internal/asset",
	"asset_endpoints": "internal/asset",
	"asset_sites":     "internal/asset",
}

var (
	// tableDDLRe 按出现顺序认出建表，改表名与删表：依次重放后得到全部迁移跑完时库里的表。
	tableDDLRe      = regexp.MustCompile(`(?im)^\s*(?:CREATE\s+TABLE\s+([a-z_][a-z0-9_]*)\b|ALTER\s+TABLE\s+([a-z_][a-z0-9_]*)\s+RENAME\s+TO\s+([a-z_][a-z0-9_]*)\b|DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([a-z_][a-z0-9_]*)\b)`)
	migrationNameRe = regexp.MustCompile(`^([0-9]{5})_[a-z0-9_]+\.sql$`)
	sqlVerbRe       = regexp.MustCompile(`(?i)\b(SELECT|INSERT\s+INTO|UPDATE|DELETE\s+FROM)\b`)
	sqlIdentRe      = regexp.MustCompile(`(?i)\b(?:FROM|JOIN|INTO|UPDATE)\s+([a-z_][a-z0-9_]*)\b`)
)

func TestMigrationTablesHaveRegisteredOwners(t *testing.T) {
	dir := filepath.Join("..", "pgdb", "migrations")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	// tables 是重放到当前的表，值为最后建出或改名出它的迁移。
	tables := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		for _, m := range tableDDLRe.FindAllStringSubmatch(up, -1) {
			switch {
			case m[1] != "":
				tables[m[1]] = e.Name()
			case m[2] != "":
				delete(tables, m[2])
				tables[m[3]] = e.Name()
			default:
				delete(tables, m[4])
			}
		}
	}
	for tbl, file := range tables {
		owner, ok := tableOwners[tbl]
		if !ok {
			t.Errorf("table %q in %s has no registered owner in tableOwners", tbl, file)
			continue
		}
		if _, ok := expectedPackages[owner]; !ok {
			t.Errorf("table %q owner %q is not a registered package", tbl, owner)
		}
	}
	for tbl := range tableOwners {
		if _, ok := tables[tbl]; !ok {
			t.Errorf("registered table %q missing from migrations", tbl)
		}
	}
}

// 迁移链从压平的基线 NNNNN_init.sql 建起（编号是压平时链上的最新版本），之后的迁移编号都比它大。
func TestNewMigrationsNumberAboveTheFlattenedBaseline(t *testing.T) {
	dir := filepath.Join("..", "pgdb", "migrations")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	baseline, baselineNum := "", 0
	seenNums := map[int]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationNameRe.FindStringSubmatch(e.Name())
		if m == nil {
			t.Errorf("migration %q must match NNNNN_name.sql", e.Name())
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if prev, dup := seenNums[n]; dup {
			t.Errorf("duplicate migration number %d: %s and %s", n, prev, e.Name())
		}
		seenNums[n] = e.Name()
		if strings.HasSuffix(e.Name(), "_init.sql") {
			if baseline != "" {
				t.Errorf("two baselines: %s and %s", baseline, e.Name())
			}
			baseline, baselineNum = e.Name(), n
		}
	}
	if baseline == "" {
		t.Fatal("missing the flattened baseline NNNNN_init.sql")
	}
	for n, name := range seenNums {
		if n < baselineNum {
			t.Errorf("migration %q must number above the baseline %s", name, baseline)
		}
	}
}

func TestOnlyTheOwnerNamesATableInItsSQL(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	scanned := 0

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (d.Name() == "tmp" || d.Name() == "migrations" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		pkg := filepath.ToSlash(filepath.Dir(rel))

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, rel, src, 0)
		if err != nil {
			return err
		}
		scanned++
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			unquoted, err := strconv.Unquote(lit.Value)
			if err != nil || !sqlVerbRe.MatchString(unquoted) {
				return true
			}
			for _, m := range sqlIdentRe.FindAllStringSubmatch(unquoted, -1) {
				ident := strings.ToLower(m[1])
				if owner, ok := tableOwners[ident]; ok && owner != pkg {
					t.Errorf("%s (%s): table %q belongs to %s; access it through %s methods", rel, pkg, ident, owner, owner)
				}
				if owner, ok := viewOwners[ident]; ok && owner != pkg {
					t.Errorf("%s (%s): view %q belongs to %s; access it through %s methods", rel, pkg, ident, owner, owner)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 15 {
		t.Fatalf("only scanned %d Go files; check scan root", scanned)
	}
}

// 领域包的分页只经 pgdb（List、ListBranches、QueryLinks）：总数、上限、稳定排序与按命中排序在一处维护，索引用得上与否也只看一处。
func TestPagingGoesThroughPgdb(t *testing.T) {
	fset := token.NewFileSet()
	for _, pkg := range writerPackages {
		for _, f := range parsePackage(t, fset, pkg) {
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "OFFSET") {
					t.Errorf("%s pages with its own OFFSET: use pgdb.List or pgdb.ListBranches", fset.Position(lit.Pos()))
				}
				return true
			})
		}
	}
}
