package asset

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

// SQLClause 是布尔检索 DSL 编译出的 SQL WHERE 片段 (占位符为 ?, 由 Rebind 改写为 $1..$N).
type SQLClause struct {
	SQL  string
	Args []any
}

// addrText 匹配只由 text(inet) 可能输出的字符组成的词.
var addrText = regexp.MustCompile(`^[0-9A-Fa-f.:/]*$`)

var globReplacer = strings.NewReplacer("*", "%", "?", "_")

// Rebind 将 SQL 中的 ? 占位符依次改写为 $start 起的参数编号 (跳过单引号字面量).
func Rebind(sql string, start int) string {
	var sb strings.Builder
	sb.Grow(len(sql) + 16)
	inQuote := false
	idx := start
	for i := 0; i < len(sql); i++ {
		ch := sql[i]
		if ch == '\'' {
			sb.WriteByte(ch)
			if inQuote && i+1 < len(sql) && sql[i+1] == '\'' {
				sb.WriteByte('\'')
				i++
				continue
			}
			inQuote = !inQuote
			continue
		}
		if !inQuote && ch == '?' {
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(idx))
			idx++
			continue
		}
		sb.WriteByte(ch)
	}
	return sb.String()
}

// ParseDSL 将布尔检索 DSL 编译为 assets 视图的 SQL WHERE 子句与参数 (空白串返回 nil, nil).
func ParseDSL(query string) (*SQLClause, error) {
	expr, err := rule.Parse(query)
	if err != nil {
		var inv rule.InvalidError
		if errors.As(err, &inv) {
			return nil, InvalidError{Msg: inv.Msg}
		}
		return nil, err
	}
	if expr == nil {
		return nil, nil
	}
	return compileSQL(expr), nil
}

// dslUsesField 报告查询是否引用指定字段.
func dslUsesField(query, field string) bool {
	expr, err := rule.Parse(query)
	if err != nil {
		return false
	}
	var uses func(rule.Expr) bool
	uses = func(e rule.Expr) bool {
		switch e := e.(type) {
		case *rule.OrExpr:
			return uses(e.Left) || uses(e.Right)
		case *rule.AndExpr:
			return uses(e.Left) || uses(e.Right)
		case *rule.PredExpr:
			return e.Field == field
		}
		return false
	}
	return expr != nil && uses(expr)
}

func compileSQL(expr rule.Expr) *SQLClause {
	switch e := expr.(type) {
	case *rule.OrExpr:
		return joinSQL("OR", compileSQL(e.Left), compileSQL(e.Right))
	case *rule.AndExpr:
		return joinSQL("AND", compileSQL(e.Left), compileSQL(e.Right))
	case *rule.BareExpr:
		p := likePattern(e.Value, rule.OpContains)
		c := &SQLClause{
			SQL:  "raw_banner ILIKE ? OR http_body ILIKE ? OR http_title ILIKE ? OR http_headers ILIKE ? OR hostname ILIKE ?",
			Args: []any{p, p, p, p, p},
		}
		// 地址没有文本索引, 留着它整组 OR 都得全表扫描; 含地址里不会出现的字符的词命不中地址, 略去这一项结果不变.
		if addrText.MatchString(e.Value) {
			c.SQL += " OR text(ip) ILIKE ?"
			c.Args = append(c.Args, p)
		}
		c.SQL = "(" + c.SQL + ")"
		return c
	case *rule.PredExpr:
		return predSQL(e)
	}
	return nil
}

func joinSQL(op string, left, right *SQLClause) *SQLClause {
	args := make([]any, 0, len(left.Args)+len(right.Args))
	return &SQLClause{
		SQL:  "(" + left.SQL + " " + op + " " + right.SQL + ")",
		Args: append(append(args, left.Args...), right.Args...),
	}
}

func likePattern(val string, op rule.Op) string {
	esc := pgdb.EscapeLike(val)
	switch op {
	case rule.OpExact:
		return esc
	case rule.OpGlob:
		return globReplacer.Replace(esc)
	default:
		return "%" + esc + "%"
	}
}

func emptySQL(isEmpty string, op rule.Op) *SQLClause {
	if op == rule.OpNot {
		return &SQLClause{SQL: "NOT (" + isEmpty + ")"}
	}
	return &SQLClause{SQL: isEmpty}
}

func textSQL(col, val string, op rule.Op) *SQLClause {
	if val == "" {
		return emptySQL("("+col+" IS NULL OR "+col+" = '')", op)
	}
	p := likePattern(val, op)
	if op == rule.OpNot {
		return &SQLClause{SQL: "(" + col + " IS NULL OR " + col + " NOT ILIKE ?)", Args: []any{p}}
	}
	return &SQLClause{SQL: col + " ILIKE ?", Args: []any{p}}
}

func eqSQL(col string, val any, op rule.Op) *SQLClause {
	if op == rule.OpNot {
		return &SQLClause{SQL: col + " IS DISTINCT FROM ?", Args: []any{val}}
	}
	return &SQLClause{SQL: col + " = ?", Args: []any{val}}
}

func intArgs(nums []int64) []any {
	out := make([]any, len(nums))
	for i, n := range nums {
		out[i] = n
	}
	return out
}

func predSQL(e *rule.PredExpr) *SQLClause {
	if col, ok := rule.TextFields[e.Field]; ok {
		return textSQL(col, e.Str, e.Op)
	}
	if f, ok := rule.ExactFields[e.Field]; ok {
		if e.Empty {
			return emptySQL("("+f.Col+" IS NULL OR "+f.Col+" = '')", e.Op)
		}
		return eqSQL(f.Col, e.Str, e.Op)
	}
	if f, ok := rule.IntFields[e.Field]; ok {
		if e.Empty {
			return emptySQL(f.Col+" IS NULL", e.Op)
		}
		args := intArgs(e.Ints)
		if len(args) == 1 {
			return eqSQL(f.Col, args[0], e.Op)
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
		if e.Op == rule.OpNot {
			return &SQLClause{SQL: "(" + f.Col + " IS NULL OR " + f.Col + " NOT IN (" + ph + "))", Args: args}
		}
		return &SQLClause{SQL: f.Col + " IN (" + ph + ")", Args: args}
	}

	switch e.Field {
	case "host.ip":
		if e.Empty {
			return emptySQL("ip IS NULL", e.Op)
		}
		if e.Prefix.IsValid() {
			if e.Op == rule.OpNot {
				return &SQLClause{SQL: "(ip IS NULL OR NOT (ip <<= ?::cidr))", Args: []any{e.Str}}
			}
			return &SQLClause{SQL: "ip <<= ?::cidr", Args: []any{e.Str}}
		}
		if e.Op == rule.OpNot {
			return &SQLClause{SQL: "ip IS DISTINCT FROM ?::inet", Args: []any{e.Str}}
		}
		return &SQLClause{SQL: "ip = ?::inet", Args: []any{e.Str}}

	case "asset.organization_id":
		args := intArgs(e.Ints)
		ph := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
		in := "EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.host_id = assets.host_id AND oh.organization_id IN (" + ph + "))"
		if e.Op == rule.OpNot {
			in = "NOT " + in
		}
		return &SQLClause{SQL: in, Args: args}

	case "host.tcp_port", "host.udp_port":
		if e.Empty {
			return emptySQL(fmt.Sprintf("(transport = '%s' AND port IS NULL)", e.Transport), e.Op)
		}
		args := intArgs(e.Ints)
		if len(args) == 1 {
			if e.Op == rule.OpNot {
				return &SQLClause{SQL: fmt.Sprintf("(transport <> '%s' OR port IS DISTINCT FROM ?)", e.Transport), Args: args}
			}
			return &SQLClause{SQL: fmt.Sprintf("(transport = '%s' AND port = ?)", e.Transport), Args: args}
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")
		if e.Op == rule.OpNot {
			return &SQLClause{SQL: fmt.Sprintf("(transport <> '%s' OR port IS NULL OR port NOT IN (%s))", e.Transport, ph), Args: args}
		}
		return &SQLClause{SQL: fmt.Sprintf("(transport = '%s' AND port IN (%s))", e.Transport, ph), Args: args}

	case "service.app":
		if e.Empty {
			return emptySQL("cardinality(technologies) = 0", e.Op)
		}
		if e.Op == rule.OpExact || e.Op == rule.OpGlob {
			return &SQLClause{
				SQL:  "EXISTS (SELECT 1 FROM unnest(technologies) AS tech(v) WHERE tech.v ILIKE ?)",
				Args: []any{likePattern(e.Str, e.Op)},
			}
		}
		return textSQL("immutable_array_to_string(technologies, ',')", e.Str, e.Op)

	case "cert.san":
		if e.Empty {
			return emptySQL("cardinality(certificate_sans) = 0", e.Op)
		}
		p := likePattern(e.Str, e.Op)
		san := "EXISTS (SELECT 1 FROM unnest(certificate_sans) AS san(v) WHERE san.v ILIKE ?)"
		if e.Op == rule.OpNot {
			return &SQLClause{SQL: "NOT " + san, Args: []any{p}}
		}
		return &SQLClause{SQL: san, Args: []any{p}}

	case "asset.after", "asset.before":
		cmp := map[string]string{"asset.after": ">=", "asset.before": "<="}[e.Field]
		if e.Op == rule.OpNot {
			cmp = map[string]string{"asset.after": "<", "asset.before": ">"}[e.Field]
		}
		return &SQLClause{SQL: fmt.Sprintf("last_seen_at %s ?", cmp), Args: []any{e.Time}}
	}
	return nil
}
