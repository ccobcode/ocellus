// Package rule 提供中心与节点复用的规则解析与内存匹配: 资产/指纹布尔 DSL, 排除规则与探针规则.
package rule

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/twmb/murmur3"
	"golang.org/x/net/html"
)

const (
	maxDSLLength      = 4096
	maxDSLDepth       = 32
	maxHTMLTitleRunes = 512

	KindEndpoint = "endpoint"
	KindSite     = "site"
)

// categories 将指纹类别映射至匹配阶段 (1: 协议/服务层, 2: 中间件/框架/应用层).
var categories = map[string]int{
	"protocol":   1,
	"service":    1,
	"server":     1,
	"database":   1,
	"network":    1,
	"middleware": 2,
	"framework":  2,
	"cms":        2,
	"devops":     2,
	"app":        2,
	"other":      2,
}

func ValidCategory(cat string) bool { _, ok := categories[cat]; return ok }

func Stage(cat string) int {
	if s, ok := categories[cat]; ok {
		return s
	}
	return 2
}

type Rule struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Category string `json:"category"`
	DSL      string `json:"rule_dsl"`
}

// Revision 计算指纹规则集的确定性摘要, 供心跳比对增量下发.
func Revision(rules []Rule) string {
	sorted := slices.Clone(rules)
	slices.SortFunc(sorted, func(a, b Rule) int {
		if c := strings.Compare(a.Key, b.Key); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	h := sha256.New()
	for _, r := range sorted {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\n", r.Key, r.Name, r.Category, strings.TrimSpace(r.DSL))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

type InvalidError struct{ Msg string }

func (e InvalidError) Error() string { return e.Msg }

func (InvalidError) HTTPStatus() int { return http.StatusBadRequest }

func invalidf(format string, args ...any) error {
	return InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// ScrubNUL 将文本中的 U+0000 替换为 U+FFFD, 防止 PostgreSQL text 列报错.
func ScrubNUL(s string) string { return strings.ReplaceAll(s, "\x00", "\uFFFD") }

// ExtractHTMLTitle 从 HTML 响应体提取首个 <title> 文本 (解开字符实体并折叠空白); 注释与脚本内的 <title> 忽略.
func ExtractHTMLTitle(raw string) string {
	z := html.NewTokenizer(strings.NewReader(raw))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			if name, _ := z.TagName(); string(name) != "title" {
				continue
			}
			if z.Next() != html.TextToken {
				return ""
			}
			title := strings.Join(strings.Fields(ScrubNUL(string(z.Text()))), " ")
			if utf8.RuneCountInString(title) > maxHTMLTitleRunes {
				title = string([]rune(title)[:maxHTMLTitleRunes])
			}
			return title
		}
	}
}

// IconMMH3 按标准 76 列 MIME Base64 (每行以 \n 结尾) 计算 Shodan/FOFA 兼容的 32 位有符号 MurmurHash3 图标哈希.
func IconMMH3(raw []byte) int64 {
	enc := base64.StdEncoding.EncodeToString(raw)
	var b strings.Builder
	b.Grow(len(enc) + len(enc)/76 + 2)
	for len(enc) > 76 {
		b.WriteString(enc[:76])
		b.WriteByte('\n')
		enc = enc[76:]
	}
	if len(enc) > 0 {
		b.WriteString(enc)
		b.WriteByte('\n')
	}
	return int64(int32(murmur3.Sum32([]byte(b.String()))))
}

func NormalizeTLSVersion(raw string) (string, bool) {
	s := strings.NewReplacer(" ", "", "_", "", "v", "").Replace(strings.ToLower(strings.TrimSpace(raw)))
	switch s {
	case "ssl2", "ssl2.0":
		return "ssl2", true
	case "ssl3", "ssl3.0":
		return "ssl3", true
	case "tls1", "tls1.0", "1.0":
		return "tls1.0", true
	case "tls1.1", "1.1":
		return "tls1.1", true
	case "tls1.2", "1.2":
		return "tls1.2", true
	case "tls1.3", "1.3":
		return "tls1.3", true
	}
	return "", false
}

func NormalizeCertSerial(raw string) (string, bool) {
	s := strings.NewReplacer(":", "", " ", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(raw)))
	s = strings.TrimPrefix(s, "0x")
	if s == "" {
		return "", false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return "", false
		}
	}
	s = strings.TrimLeft(s, "0")
	if s == "" {
		s = "0"
	}
	if len(s) > 40 {
		return "", false
	}
	return s, true
}

type Op int

const (
	OpContains Op = iota // =
	OpExact              // ==
	OpGlob               // *=
	OpNot                // !=
)

func parseOp(raw string) Op {
	switch raw {
	case "!=":
		return OpNot
	case "==":
		return OpExact
	case "*=":
		return OpGlob
	default:
		return OpContains
	}
}

type Expr interface {
	isExpr()
}

type OrExpr struct{ Left, Right Expr }
type AndExpr struct{ Left, Right Expr }
type BareExpr struct{ Value string }

func (*OrExpr) isExpr()   {}
func (*AndExpr) isExpr()  {}
func (*BareExpr) isExpr() {}

type predKind int

const (
	predText predKind = iota
	predExact
	predInts
	predTransportPort
	predIP
	predPrefix
	predOrg
	predApp
	predSAN
	predTime
)

type PredExpr struct {
	Kind      predKind
	Field     string
	Column    string
	Transport string
	Op        Op
	Empty     bool
	Str       string
	Ints      []int64
	Addr      netip.Addr
	Prefix    netip.Prefix
	Time      time.Time
}

func (*PredExpr) isExpr() {}

// TextFields, ExactFields, IntFields 定义 DSL 字段到数据库列名的白名单映射 (供 SQL 编译与核对).
var TextFields = map[string]string{
	"host.hostname":     "hostname",
	"host.network":      "network_key",
	"host.asn_name":     "asn_name",
	"host.os":           "os",
	"service.banner":    "raw_banner",
	"http.header":       "http_headers",
	"http.body.content": "http_body",
	"http.body.title":   "http_title",
	"tls.cipher":        "tls_cipher",
	"cert.subject":      "certificate_subject",
	"cert.issuer":       "certificate_issuer",
}

type ExactSpec struct {
	Col  string
	Norm func(string) (string, bool)
	Want string
}

func lowerValue(v string) (string, bool) { return strings.ToLower(v), true }

func oneOf(vals ...string) func(string) (string, bool) {
	return func(v string) (string, bool) {
		v = strings.ToLower(v)
		for _, ok := range vals {
			if v == ok {
				return v, true
			}
		}
		return "", false
	}
}

var countryCodeRE = regexp.MustCompile(`^[A-Z]{2}$`)

func countryValue(v string) (string, bool) {
	v = strings.ToUpper(v)
	return v, countryCodeRE.MatchString(v)
}

var ExactFields = map[string]ExactSpec{
	"host.transport":      {"transport", oneOf("tcp", "udp"), "tcp or udp"},
	"host.country":        {"country", countryValue, "an ISO 3166-1 alpha-2 code such as CN"},
	"service.protocol":    {"protocol", lowerValue, ""},
	"service.security":    {"security", oneOf("plain", "tls"), "plain or tls"},
	"service.status":      {"status", oneOf("alive", "dead", "unknown"), "alive, dead or unknown"},
	"service.banner.hash": {"banner_sha256", lowerValue, ""},
	"http.header.hash":    {"headers_sha256", lowerValue, ""},
	"http.body.hash":      {"body_sha256", lowerValue, ""},
	"http.icon.md5":       {"icon_md5", lowerValue, ""},
	"http.icon.sha256":    {"icon_sha256", lowerValue, ""},
	"tls.version":         {"tls_version", NormalizeTLSVersion, "ssl2, ssl3, tls1.0 .. tls1.3"},
	"cert.serial":         {"certificate_serial", NormalizeCertSerial, "a hexadecimal serial number"},
	"cert.sha256":         {"certificate_sha256", lowerValue, ""},
	"asset.kind":          {"kind", oneOf(KindEndpoint, KindSite), "endpoint or site"},
}

type IntSpec struct {
	Col    string
	Lo, Hi int64
	Prefix string
}

var IntFields = map[string]IntSpec{
	"host.port":        {Col: "port", Lo: 0, Hi: 65535},
	"host.asn":         {Col: "asn", Lo: 0, Hi: 4294967295, Prefix: "AS"},
	"http.status_code": {Col: "http_status_code", Lo: 0, Hi: 999},
	"http.icon.hash":   {Col: "icon_hash", Lo: math.MinInt64, Hi: math.MaxInt64},
	"asset.network_id": {Col: "network_id", Lo: 1, Hi: math.MaxInt64},
}

var (
	organizationSpec = IntSpec{Col: "organization_id", Lo: 1, Hi: math.MaxInt64}
	portSpec         = IntSpec{Col: "port", Lo: 0, Hi: 65535}
)

var dslFields = []string{
	"host.ip", "host.port", "host.tcp_port", "host.udp_port", "host.transport", "host.hostname", "host.network", "host.asn", "host.asn_name", "host.country", "host.os",
	"service.protocol", "service.security", "service.status", "service.banner", "service.banner.hash", "service.app",
	"http.status_code", "http.header", "http.header.hash", "http.body.content", "http.body.title", "http.body.hash", "http.icon.hash", "http.icon.md5", "http.icon.sha256",
	"tls.version", "tls.cipher",
	"cert.subject", "cert.issuer", "cert.san", "cert.serial", "cert.sha256",
	"asset.kind", "asset.network_id", "asset.organization_id", "asset.after", "asset.before",
}

var globFields = []string{
	"host.hostname", "host.network", "host.asn_name", "host.os", "service.banner", "service.app",
	"http.header", "http.body.content", "http.body.title",
	"tls.cipher", "cert.subject", "cert.issuer", "cert.san",
}

func isDSLField(name string) bool { return slices.Contains(dslFields, name) }

func globNotSupported(field string) error {
	return invalidf("%s does not support *= (it applies to text fields: %s)", field, strings.Join(globFields, ", "))
}

type tokenKind int

const (
	tokWord tokenKind = iota
	tokOp
	tokAnd
	tokOr
	tokLParen
	tokRParen
	tokEOF
)

type token struct {
	kind   tokenKind
	value  string
	quoted bool
	pos    int
}

func (t token) String() string {
	if t.kind == tokEOF {
		return "the end of the query"
	}
	return strconv.Quote(t.value)
}

func tokenize(input string) ([]token, error) {
	var tokens []token
	runes := []rune(input)
	n := len(runes)
	add := func(kind tokenKind, value string, at int) {
		tokens = append(tokens, token{kind: kind, value: value, pos: at + 1})
	}
	for i := 0; i < n; {
		r := runes[i]
		var next rune
		if i+1 < n {
			next = runes[i+1]
		}
		switch {
		case unicode.IsSpace(r):
			i++
		case r == '(':
			add(tokLParen, "(", i)
			i++
		case r == ')':
			add(tokRParen, ")", i)
			i++
		case r == '&' || r == '|':
			if next != r {
				return nil, invalidf("%q at position %d is not an operator (write %c%c)", string(r), i+1, r, r)
			}
			kind := tokAnd
			if r == '|' {
				kind = tokOr
			}
			add(kind, string([]rune{r, r}), i)
			i += 2
		case r == '!':
			if next != '=' {
				return nil, invalidf(`"!" at position %d is not an operator (negate a field with field!=value)`, i+1)
			}
			add(tokOp, "!=", i)
			i += 2
		case r == '*' && next == '=':
			add(tokOp, "*=", i)
			i += 2
		case r == '=':
			if next == '=' {
				add(tokOp, "==", i)
				i += 2
			} else {
				add(tokOp, "=", i)
				i++
			}
		case r == '"' || r == '\'':
			var sb strings.Builder
			j := i + 1
			for ; j < n && runes[j] != r; j++ {
				if runes[j] == '\\' && j+1 < n {
					j++
				}
				sb.WriteRune(runes[j])
			}
			if j >= n {
				return nil, invalidf("the quote at position %d is not closed", i+1)
			}
			tokens = append(tokens, token{kind: tokWord, value: sb.String(), quoted: true, pos: i + 1})
			i = j + 1
		default:
			j := i
			for j < n && !endsWord(runes, j) {
				j++
			}
			word := string(runes[i:j])
			switch strings.ToUpper(word) {
			case "AND":
				add(tokAnd, word, i)
			case "OR":
				add(tokOr, word, i)
			default:
				add(tokWord, word, i)
			}
			i = j
		}
	}
	tokens = append(tokens, token{kind: tokEOF, pos: n + 1})
	return tokens, nil
}

func endsWord(runes []rune, j int) bool {
	r := runes[j]
	if unicode.IsSpace(r) || strings.ContainsRune(`()=!&|"'`, r) {
		return true
	}
	return r == '*' && j+1 < len(runes) && runes[j+1] == '='
}

type parser struct {
	tokens []token
	pos    int
	depth  int
}

func (p *parser) peek() token { return p.tokens[p.pos] }

func (p *parser) next() token {
	t := p.tokens[p.pos]
	if t.kind != tokEOF {
		p.pos++
	}
	return t
}

// Parse 将布尔 DSL 编译为校验后的语法树; 空白串返回 (nil, nil).
func Parse(query string) (Expr, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if len(q) > maxDSLLength {
		return nil, invalidf("query is %d bytes, the limit is %d", len(q), maxDSLLength)
	}
	tokens, err := tokenize(q)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	expr, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		if t.kind == tokRParen {
			return nil, invalidf(`the ")" at position %d has no matching "("`, t.pos)
		}
		return nil, invalidf("unexpected %s at position %d", t, t.pos)
	}
	return expr, nil
}

func (p *parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &OrExpr{Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Expr, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		switch p.peek().kind {
		case tokAnd:
			p.next()
		case tokWord, tokLParen:
		default:
			return left, nil
		}
		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		left = &AndExpr{Left: left, Right: right}
	}
}

func (p *parser) parsePrimary() (Expr, error) {
	t := p.peek()
	switch t.kind {
	case tokLParen:
		if p.depth >= maxDSLDepth {
			return nil, invalidf("query nests parentheses deeper than %d levels", maxDSLDepth)
		}
		p.next()
		p.depth++
		inner, err := p.parseOr()
		p.depth--
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, invalidf(`the "(" at position %d is not closed`, t.pos)
		}
		p.next()
		return inner, nil

	case tokWord:
		p.next()
		if p.peek().kind != tokOp {
			return parseBareWord(t)
		}
		op := p.next()
		v := p.peek()
		if v.kind != tokWord {
			return nil, missingValue(t, op, v)
		}
		p.next()
		return buildPred(t.value, op.value, v.value)

	case tokEOF:
		if p.pos > 0 {
			prev := p.tokens[p.pos-1]
			return nil, invalidf("a condition is expected after %s at position %d", prev, prev.pos)
		}
		return nil, invalidf("a condition is expected")

	case tokOp:
		return nil, invalidf("%s at position %d has no field before it", t, t.pos)
	}
	return nil, invalidf("unexpected %s at position %d", t, t.pos)
}

func missingValue(field, op, got token) error {
	switch got.kind {
	case tokOp:
		return invalidf("unexpected %s after %s%s at position %d (operators are =, ==, != and *=)", got, field.value, op.value, got.pos)
	case tokAnd, tokOr:
		if got.value != "&&" && got.value != "||" {
			return invalidf("%s%s is missing a value (quote %q to use it as a value)", field.value, op.value, got.value)
		}
	}
	return invalidf("%s%s at position %d is missing a value", field.value, op.value, op.pos)
}

var misusedOpRE = regexp.MustCompile(`^([A-Za-z0-9_.]+)([<>:~]+)`)

func parseBareWord(t token) (Expr, error) {
	if t.value == "" {
		return nil, invalidf("the empty search word at position %d matches nothing", t.pos)
	}
	if !t.quoted {
		if strings.EqualFold(t.value, "NOT") {
			return nil, invalidf("NOT at position %d is not an operator (negate a field with field!=value)", t.pos)
		}
		if m := misusedOpRE.FindStringSubmatch(t.value); m != nil {
			cand := strings.ToLower(m[1])
			if isDSLField(cand) {
				return nil, unsupportedOp(cand, m[2])
			}
			if !strings.Contains(cand, ".") {
				return nil, invalidf("field %q must use an object namespace (for example host.port, host.tcp_port, http.header, http.body.title, http.body.content, service.banner)", cand)
			}
		}
	}
	return &BareExpr{Value: t.value}, nil
}

func unsupportedOp(field, op string) error {
	return invalidf("%s does not support %q (operators are =, ==, != and *=)", field, op)
}

var dslTimeLayouts = []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"}

func parseDSLTime(val string) (time.Time, error) {
	var err error
	for _, layout := range dslTimeLayouts {
		var t time.Time
		if t, err = time.ParseInLocation(layout, val, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, err
}

func parseInts(key string, f IntSpec, val string) ([]int64, error) {
	var nums []int64
	for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		s := part
		if p := len(f.Prefix); p > 0 && len(s) > p && strings.EqualFold(s[:p], f.Prefix) {
			s = s[p:]
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, invalidf("%s value %q is not a number", key, part)
		}
		if n < f.Lo || n > f.Hi {
			return nil, invalidf("%s value %d is out of range (%d..%d)", key, n, f.Lo, f.Hi)
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return nil, invalidf("%s value %q is not a number", key, val)
	}
	return nums, nil
}

func buildPred(rawKey, rawOp, rawVal string) (*PredExpr, error) {
	key := strings.ToLower(strings.TrimSpace(rawKey))
	val := strings.TrimSpace(rawVal)
	op := parseOp(rawOp)

	if col, ok := TextFields[key]; ok {
		return &PredExpr{Kind: predText, Field: key, Column: col, Op: op, Empty: val == "", Str: val}, nil
	}
	if f, ok := ExactFields[key]; ok {
		if op == OpGlob {
			return nil, globNotSupported(key)
		}
		if val == "" {
			return &PredExpr{Kind: predExact, Field: key, Column: f.Col, Op: op, Empty: true}, nil
		}
		v, ok := f.Norm(val)
		if !ok {
			return nil, invalidf("%s=%q is not valid (want %s)", key, val, f.Want)
		}
		return &PredExpr{Kind: predExact, Field: key, Column: f.Col, Op: op, Str: v}, nil
	}
	if f, ok := IntFields[key]; ok {
		if op == OpGlob {
			return nil, globNotSupported(key)
		}
		if val == "" {
			return &PredExpr{Kind: predInts, Field: key, Column: f.Col, Op: op, Empty: true}, nil
		}
		nums, err := parseInts(key, f, val)
		if err != nil {
			return nil, err
		}
		return &PredExpr{Kind: predInts, Field: key, Column: f.Col, Op: op, Ints: nums}, nil
	}

	switch key {
	case "host.ip":
		if op == OpGlob {
			return nil, invalidf("%s does not support *= (write a network such as host.ip=10.0.0.0/8)", key)
		}
		if val == "" {
			return &PredExpr{Kind: predIP, Field: key, Column: "ip", Op: op, Empty: true}, nil
		}
		if strings.Contains(val, "/") {
			pfx, err := netip.ParsePrefix(val)
			if err != nil {
				return nil, invalidf("%s=%q is not a valid CIDR network", key, val)
			}
			return &PredExpr{Kind: predPrefix, Field: key, Column: "ip", Op: op, Str: val, Prefix: pfx}, nil
		}
		addr, err := netip.ParseAddr(val)
		if err != nil || addr.Zone() != "" {
			return nil, invalidf("%s=%q is not an IP address or a CIDR network", key, val)
		}
		return &PredExpr{Kind: predIP, Field: key, Column: "ip", Op: op, Str: addr.String(), Addr: addr.Unmap()}, nil

	case "asset.organization_id":
		if op == OpGlob {
			return nil, globNotSupported(key)
		}
		if val == "" {
			return nil, invalidf("%s needs an organization id", key)
		}
		nums, err := parseInts(key, organizationSpec, val)
		if err != nil {
			return nil, err
		}
		return &PredExpr{Kind: predOrg, Field: key, Op: op, Ints: nums}, nil

	case "host.tcp_port", "host.udp_port":
		if op == OpGlob {
			return nil, globNotSupported(key)
		}
		tr := "tcp"
		if key == "host.udp_port" {
			tr = "udp"
		}
		if val == "" {
			return &PredExpr{Kind: predTransportPort, Field: key, Transport: tr, Op: op, Empty: true}, nil
		}
		nums, err := parseInts(key, portSpec, val)
		if err != nil {
			return nil, err
		}
		return &PredExpr{Kind: predTransportPort, Field: key, Transport: tr, Op: op, Ints: nums}, nil

	case "service.app":
		return &PredExpr{Kind: predApp, Field: key, Op: op, Empty: val == "", Str: val}, nil

	case "cert.san":
		return &PredExpr{Kind: predSAN, Field: key, Op: op, Empty: val == "", Str: val}, nil

	case "asset.after", "asset.before":
		if op == OpGlob {
			return nil, globNotSupported(key)
		}
		t, err := parseDSLTime(val)
		if err != nil {
			return nil, invalidf("%s=%q is not a date (want 2006-01-02, 2006-01-02 15:04:05 or RFC 3339)", key, val)
		}
		return &PredExpr{Kind: predTime, Field: key, Op: op, Time: t}, nil
	}

	if f := strings.TrimRight(key, "<>:~"); f != key && isDSLField(f) {
		return nil, unsupportedOp(f, key[len(f):]+rawOp)
	}
	if !strings.Contains(key, ".") {
		return nil, invalidf("field %q must use an object namespace (for example host.port, host.tcp_port, http.header, http.body.title, http.body.content, service.banner)", key)
	}
	return nil, invalidf("unknown field %q (want one of %s)", key, strings.Join(dslFields, ", "))
}
