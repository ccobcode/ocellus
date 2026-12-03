package asset

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/rule"
)

// dslSQLWords 是 DSL 编译出的 SQL 里允许出现的全部标识符与关键字: 字段表里的列名, 编译器写死的列, 函数, 别名, 关键字与类型名.
// 用户输入只能经 Args 进入查询; 片段里出现这之外的词 (或下面之外的字面量) 就说明有输入漏进了 SQL 文本.
func dslSQLWords() map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(`
		raw_banner http_body http_title http_headers hostname ip transport port technologies certificate_sans last_seen_at
		text cardinality unnest immutable_array_to_string tech san v tech.v san.v
		organization_hosts oh oh.host_id oh.organization_id assets.host_id
		AND OR NOT IS NULL ILIKE IN DISTINCT FROM EXISTS SELECT WHERE AS cidr inet`) {
		words[w] = true
	}
	for _, col := range rule.TextFields {
		words[col] = true
	}
	for _, f := range rule.ExactFields {
		words[f.Col] = true
	}
	for _, f := range rule.IntFields {
		words[f.Col] = true
	}
	return words
}

// dslSQLLiterals 是编译器自己写进 SQL 的常量字面量 (空串判断, 数组拼接的分隔符, 传输层).
var dslSQLLiterals = map[string]bool{`''`: true, `','`: true, `'tcp'`: true, `'udp'`: true, `0`: true, `1`: true}

var (
	dslSQLTokenRE    = regexp.MustCompile(`^(?:\s+|'(?:[^']|'')*'|[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)?|[0-9]+|<<=|<>|<=|>=|::|[=<>(),?])`)
	dslPlaceholderRE = regexp.MustCompile(`\$[0-9]+`)
)

// checkDSLClause 断言编译结果只由白名单词, 编译器常量字面量, 运算符, 平衡的括号与 ? 占位符组成, 占位符个数等于 len(Args),
// Args 只有编译器产出的类型, 且 Rebind 把占位符按序改写为 $start..$(start+len(Args)-1).
func checkDSLClause(t *testing.T, query string, c *SQLClause, words map[string]bool) {
	t.Helper()
	sql, depth, marks := c.SQL, 0, 0
	for sql != "" {
		tok := dslSQLTokenRE.FindString(sql)
		if tok == "" {
			t.Fatalf("query %q: SQL %q has unexpected text at %q", query, c.SQL, sql)
		}
		sql = sql[len(tok):]
		switch {
		case strings.TrimSpace(tok) == "":
		case tok[0] == '\'' || (tok[0] >= '0' && tok[0] <= '9'):
			if !dslSQLLiterals[tok] {
				t.Fatalf("query %q: SQL %q contains literal %s that the compiler does not emit", query, c.SQL, tok)
			}
		case tok == "(":
			depth++
		case tok == ")":
			if depth--; depth < 0 {
				t.Fatalf("query %q: SQL %q closes a parenthesis it never opened", query, c.SQL)
			}
		case tok == "?":
			marks++
		case strings.ContainsAny(tok[:1], "=<>,:"):
		default:
			if !words[tok] {
				t.Fatalf("query %q: SQL %q contains word %q outside the whitelist", query, c.SQL, tok)
			}
		}
	}
	if depth != 0 {
		t.Fatalf("query %q: SQL %q leaves %d parentheses open", query, c.SQL, depth)
	}
	if marks != len(c.Args) {
		t.Fatalf("query %q: SQL %q has %d placeholders for %d args", query, c.SQL, marks, len(c.Args))
	}
	for _, a := range c.Args {
		switch a.(type) {
		case string, int64, time.Time:
		default:
			t.Fatalf("query %q: arg %#v has type %T", query, a, a)
		}
	}
	const start = 4
	bound := Rebind(c.SQL, start)
	got := dslPlaceholderRE.FindAllString(bound, -1)
	if len(got) != len(c.Args) || strings.Contains(bound, "?") {
		t.Fatalf("query %q: Rebind(%q) = %q, want %d $n placeholders and no ?", query, c.SQL, bound, len(c.Args))
	}
	for i, p := range got {
		if p != "$"+strconv.Itoa(start+i) {
			t.Fatalf("query %q: Rebind placeholder #%d is %s, want $%d", query, i, p, start+i)
		}
	}
}

// FuzzParseDSL: 任意输入要么得到 InvalidError, 要么得到只含白名单 SQL 的子句 (空白输入得到 nil), 用户的字节只进 Args.
func FuzzParseDSL(f *testing.F) {
	for _, tc := range parseDSLCases {
		f.Add(tc.query)
	}
	for _, dsl := range seedFingerprints(f) {
		f.Add(dsl)
	}
	for _, q := range []string{
		`'; DROP TABLE hosts; --`,
		`http.body.title="x' OR '1'='1"`,
		`host.tcp_port!="22, 80" || host.udp_port=""`,
		`cert.san!="" && service.app!=nginx && service.app*="ng?nx*"`,
		`host.ip!=10.0.0.0/8 && host.ip!=192.0.2.1 && host.ip=""`,
		`asset.after=2024-01-02 && asset.before!="2024-01-02 15:04:05" && host.asn="AS13335,15169"`,
		`((((admin)))) OR "quoted \" word" AND NOT`,
		`host.country=cn && asset.kind=site && tls.version="" && http.icon.hash=-1`,
	} {
		f.Add(q)
	}
	words := dslSQLWords()
	f.Fuzz(func(t *testing.T, query string) {
		c, err := ParseDSL(query)
		if err != nil {
			var inv InvalidError
			if !errors.As(err, &inv) {
				t.Fatalf("query %q: error %v is not an InvalidError", query, err)
			}
			return
		}
		if c == nil {
			if strings.TrimSpace(query) != "" {
				t.Fatalf("query %q: nil clause for non-blank input", query)
			}
			return
		}
		checkDSLClause(t, query, c, words)
	})
}
