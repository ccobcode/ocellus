package rule

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Subject 为单条资产/观测的规则求值快照, 首次求值时延迟计算并缓存小写文本与哈希.
type Subject struct {
	Kind               string
	NetworkID          int64
	NetworkKey         string
	IP                 string
	Hostname           string
	Port               int
	Transport          string
	Protocol           string
	Security           string
	Status             string
	RawBanner          string
	BannerSHA256       string
	HTTPStatusCode     *int
	HTTPTitle          string
	HTTPHeaders        string
	HeadersSHA256      string
	HTTPBody           string
	BodySHA256         string
	IconHash           *int64
	IconMD5            string
	IconSHA256         string
	TLSVersion         string
	TLSCipher          string
	CertificateSHA256  string
	CertificateSubject string
	CertificateIssuer  string
	CertificateSerial  string
	CertificateSANs    []string
	Technologies       []string
	Country            string
	ASN                *int
	ASNName            string
	OS                 string
	OrganizationIDs    []int64
	LastSeenAt         time.Time

	prepared   bool
	hasAddr    bool
	addr       netip.Addr
	hasHTTP    bool
	hasTLS     bool
	lowerCols  map[string]string
	lowerSANs  []string
	lowerTechs []string
	techJoined string
}

func (s *Subject) prepare() {
	if s.prepared {
		return
	}
	s.prepared = true
	if a, err := netip.ParseAddr(strings.TrimSpace(s.IP)); err == nil {
		s.addr, s.hasAddr = a.Unmap(), true
		s.IP = s.addr.String()
	}
	if s.Transport == "" {
		s.Transport = "tcp"
	} else {
		s.Transport = strings.ToLower(s.Transport)
	}
	if s.Security == "" {
		s.Security = "plain"
	} else {
		s.Security = strings.ToLower(s.Security)
	}
	if s.Status == "" {
		s.Status = "alive"
	} else {
		s.Status = strings.ToLower(s.Status)
	}
	if s.Kind == "" {
		if s.Hostname != "" {
			s.Kind = KindSite
		} else {
			s.Kind = KindEndpoint
		}
	}
	if s.HTTPTitle == "" && s.HTTPBody != "" {
		s.HTTPTitle = ExtractHTMLTitle(s.HTTPBody)
	}
	s.hasHTTP = s.HTTPStatusCode != nil || s.HTTPHeaders != "" || s.HTTPBody != "" || s.HTTPTitle != "" ||
		s.IconHash != nil || s.IconMD5 != "" || s.IconSHA256 != "" || s.BodySHA256 != "" || s.HeadersSHA256 != ""
	s.hasTLS = s.Security == "tls" || s.TLSVersion != "" || s.CertificateSHA256 != ""

	s.lowerCols = map[string]string{
		"hostname":            strings.ToLower(s.Hostname),
		"network_key":         strings.ToLower(s.NetworkKey),
		"asn_name":            strings.ToLower(s.ASNName),
		"os":                  strings.ToLower(s.OS),
		"raw_banner":          strings.ToLower(s.RawBanner),
		"http_headers":        strings.ToLower(s.HTTPHeaders),
		"http_body":           strings.ToLower(s.HTTPBody),
		"http_title":          strings.ToLower(s.HTTPTitle),
		"tls_cipher":          strings.ToLower(s.TLSCipher),
		"certificate_subject": strings.ToLower(s.CertificateSubject),
		"certificate_issuer":  strings.ToLower(s.CertificateIssuer),
	}
	s.lowerSANs = make([]string, len(s.CertificateSANs))
	for i, san := range s.CertificateSANs {
		s.lowerSANs[i] = strings.ToLower(san)
	}
	s.refreshTechs()
}

func (s *Subject) refreshTechs() {
	s.lowerTechs = make([]string, len(s.Technologies))
	for i, t := range s.Technologies {
		s.lowerTechs[i] = strings.ToLower(t)
	}
	s.techJoined = strings.Join(s.lowerTechs, ",")
}

func textHash(cached *string, raw string) string {
	if *cached != "" || raw == "" {
		return strings.ToLower(*cached)
	}
	sum := sha256.Sum256([]byte(raw))
	*cached = hex.EncodeToString(sum[:])
	return *cached
}

func (s *Subject) exactCol(col string) string {
	switch col {
	case "transport":
		return s.Transport
	case "country":
		return strings.ToUpper(s.Country)
	case "protocol":
		return strings.ToLower(s.Protocol)
	case "security":
		return s.Security
	case "status":
		return s.Status
	case "banner_sha256":
		return textHash(&s.BannerSHA256, s.RawBanner)
	case "headers_sha256":
		return textHash(&s.HeadersSHA256, s.HTTPHeaders)
	case "body_sha256":
		return textHash(&s.BodySHA256, s.HTTPBody)
	case "icon_md5":
		return strings.ToLower(s.IconMD5)
	case "icon_sha256":
		return strings.ToLower(s.IconSHA256)
	case "tls_version":
		v, _ := NormalizeTLSVersion(s.TLSVersion)
		return v
	case "certificate_serial":
		v, _ := NormalizeCertSerial(s.CertificateSerial)
		return v
	case "certificate_sha256":
		return strings.ToLower(s.CertificateSHA256)
	case "kind":
		return s.Kind
	}
	return ""
}

func (s *Subject) intCol(col string) (int64, bool) {
	switch col {
	case "port":
		if s.Port <= 0 {
			return 0, false
		}
		return int64(s.Port), true
	case "asn":
		if s.ASN == nil {
			return 0, false
		}
		return int64(*s.ASN), true
	case "http_status_code":
		if s.HTTPStatusCode == nil {
			return 0, false
		}
		return int64(*s.HTTPStatusCode), true
	case "icon_hash":
		if s.IconHash == nil {
			return 0, false
		}
		return *s.IconHash, true
	case "network_id":
		if s.NetworkID <= 0 {
			return 1, true
		}
		return s.NetworkID, true
	}
	return 0, false
}

func Eval(expr Expr, s *Subject) bool {
	if expr == nil {
		return true
	}
	s.prepare()
	return evalNode(expr, s)
}

func evalNode(expr Expr, s *Subject) bool {
	switch e := expr.(type) {
	case *OrExpr:
		return evalNode(e.Left, s) || evalNode(e.Right, s)
	case *AndExpr:
		return evalNode(e.Left, s) && evalNode(e.Right, s)
	case *BareExpr:
		needle := strings.ToLower(e.Value)
		for _, col := range []string{"raw_banner", "http_body", "http_title", "http_headers", "hostname"} {
			if strings.Contains(s.lowerCols[col], needle) {
				return true
			}
		}
		return strings.Contains(strings.ToLower(s.IP), needle)
	case *PredExpr:
		return evalPred(e, s)
	}
	return false
}

func evalPred(e *PredExpr, s *Subject) bool {
	switch e.Kind {
	case predText:
		v := s.lowerCols[e.Column]
		if e.Empty {
			return (v == "") != (e.Op == OpNot)
		}
		matched := matchText(v, strings.ToLower(e.Str), e.Op)
		if e.Op == OpNot {
			return v == "" || !matched
		}
		return matched

	case predExact:
		v := s.exactCol(e.Column)
		if e.Empty {
			return (v == "") != (e.Op == OpNot)
		}
		return (v == e.Str) != (e.Op == OpNot)

	case predInts:
		n, ok := s.intCol(e.Column)
		if e.Empty {
			return (!ok) != (e.Op == OpNot)
		}
		if !ok {
			return e.Op == OpNot
		}
		in := slices.Contains(e.Ints, n)
		return in != (e.Op == OpNot)

	case predTransportPort:
		if e.Empty {
			isEmpty := s.Transport == e.Transport && s.Port <= 0
			return isEmpty != (e.Op == OpNot)
		}
		hit := s.Transport == e.Transport && s.Port > 0 && slices.Contains(e.Ints, int64(s.Port))
		return hit != (e.Op == OpNot)

	case predIP:
		if e.Empty {
			return (!s.hasAddr) != (e.Op == OpNot)
		}
		hit := s.hasAddr && s.addr == e.Addr
		return hit != (e.Op == OpNot)

	case predPrefix:
		hit := s.hasAddr && e.Prefix.Contains(s.addr)
		return hit != (e.Op == OpNot)

	case predOrg:
		hit := false
		for _, id := range e.Ints {
			if slices.Contains(s.OrganizationIDs, id) {
				hit = true
				break
			}
		}
		return hit != (e.Op == OpNot)

	case predApp:
		if e.Empty {
			return (len(s.lowerTechs) == 0) != (e.Op == OpNot)
		}
		needle := strings.ToLower(e.Str)
		if e.Op == OpExact || e.Op == OpGlob {
			for _, tech := range s.lowerTechs {
				if matchText(tech, needle, e.Op) {
					return true
				}
			}
			return false
		}
		matched := matchText(s.techJoined, needle, OpContains)
		if e.Op == OpNot {
			return s.techJoined == "" || !matched
		}
		return matched

	case predSAN:
		if e.Empty {
			return (len(s.lowerSANs) == 0) != (e.Op == OpNot)
		}
		needle := strings.ToLower(e.Str)
		hit := false
		for _, san := range s.lowerSANs {
			if matchText(san, needle, e.Op) {
				hit = true
				break
			}
		}
		return hit != (e.Op == OpNot)

	case predTime:
		if s.LastSeenAt.IsZero() {
			return false
		}
		if e.Field == "asset.after" {
			if e.Op == OpNot {
				return s.LastSeenAt.Before(e.Time)
			}
			return !s.LastSeenAt.Before(e.Time)
		}
		if e.Op == OpNot {
			return s.LastSeenAt.After(e.Time)
		}
		return !s.LastSeenAt.After(e.Time)
	}
	return false
}

// matchText 按比较符匹配已转小写的文本 (OpNot 亦以包含语义求基础命中, 由调用方取反).
func matchText(s, pat string, op Op) bool {
	if s == "" {
		return false
	}
	switch op {
	case OpExact:
		return s == pat
	case OpGlob:
		return matchGlob(s, pat)
	default:
		return strings.Contains(s, pat)
	}
}

// matchGlob 实现线性时间 * / ? 通配符匹配 (入参须已小写).
func matchGlob(s, p string) bool {
	sr, pr := []rune(s), []rune(p)
	si, pi, starIdx, matchIdx := 0, 0, -1, 0
	for si < len(sr) {
		if pi < len(pr) && (pr[pi] == '?' || pr[pi] == sr[si]) {
			si++
			pi++
		} else if pi < len(pr) && pr[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pr) && pr[pi] == '*' {
		pi++
	}
	return pi == len(pr)
}

type compiledRule struct {
	order int
	rule  Rule
	expr  Expr
}

type bucket struct {
	byPort   map[int][]compiledRule
	httpOnly []compiledRule
	tlsOnly  []compiledRule
	general  []compiledRule
}

func newBucket() bucket { return bucket{byPort: map[int][]compiledRule{}} }

func (b *bucket) add(cr compiledRule) {
	if ports, ok := pinnedPorts(cr.expr); ok && len(ports) > 0 {
		for _, p := range ports {
			b.byPort[p] = append(b.byPort[p], cr)
		}
		return
	}
	switch {
	case requiresHTTP(cr.expr):
		b.httpOnly = append(b.httpOnly, cr)
	case requiresTLS(cr.expr):
		b.tlsOnly = append(b.tlsOnly, cr)
	default:
		b.general = append(b.general, cr)
	}
}

func (b *bucket) eval(s *Subject, matched *[]compiledRule) {
	run := func(list []compiledRule) {
		for _, cr := range list {
			if evalNode(cr.expr, s) {
				*matched = append(*matched, cr)
			}
		}
	}
	if s.Port > 0 {
		if list, ok := b.byPort[s.Port]; ok {
			run(list)
		}
	}
	if s.hasHTTP {
		run(b.httpOnly)
	}
	if s.hasTLS {
		run(b.tlsOnly)
	}
	run(b.general)
}

// pinnedPorts 提取表达式必需的有限端口集合; 无端口收窄时返回 false.
func pinnedPorts(expr Expr) ([]int, bool) {
	switch e := expr.(type) {
	case *AndExpr:
		lp, lok := pinnedPorts(e.Left)
		rp, rok := pinnedPorts(e.Right)
		switch {
		case lok && rok:
			var inter []int
			for _, p := range lp {
				if slices.Contains(rp, p) {
					inter = append(inter, p)
				}
			}
			return inter, true
		case lok:
			return lp, true
		case rok:
			return rp, true
		}
	case *OrExpr:
		lp, lok := pinnedPorts(e.Left)
		rp, rok := pinnedPorts(e.Right)
		if lok && rok {
			out := slices.Clone(lp)
			for _, p := range rp {
				if !slices.Contains(out, p) {
					out = append(out, p)
				}
			}
			return out, true
		}
	case *PredExpr:
		if (e.Kind == predTransportPort || (e.Kind == predInts && e.Field == "host.port")) && !e.Empty && e.Op != OpNot {
			out := make([]int, 0, len(e.Ints))
			for _, n := range e.Ints {
				if n >= 1 && n <= 65535 {
					out = append(out, int(n))
				}
			}
			return out, len(out) > 0
		}
	}
	return nil, false
}

// requiresHTTP 报告表达式在无 HTTP 信号时是否恒为假.
func requiresHTTP(expr Expr) bool {
	switch e := expr.(type) {
	case *AndExpr:
		return requiresHTTP(e.Left) || requiresHTTP(e.Right)
	case *OrExpr:
		return requiresHTTP(e.Left) && requiresHTTP(e.Right)
	case *PredExpr:
		return strings.HasPrefix(e.Field, "http.") && !e.Empty && e.Op != OpNot
	}
	return false
}

// requiresTLS 报告表达式在无 TLS/证书信号时是否恒为假.
func requiresTLS(expr Expr) bool {
	switch e := expr.(type) {
	case *AndExpr:
		return requiresTLS(e.Left) || requiresTLS(e.Right)
	case *OrExpr:
		return requiresTLS(e.Left) && requiresTLS(e.Right)
	case *PredExpr:
		if e.Field == "service.security" && !e.Empty && e.Op != OpNot && e.Str == "tls" {
			return true
		}
		return (strings.HasPrefix(e.Field, "tls.") || strings.HasPrefix(e.Field, "cert.")) && !e.Empty && e.Op != OpNot
	}
	return false
}

func refsServiceApp(expr Expr) bool {
	switch e := expr.(type) {
	case *AndExpr:
		return refsServiceApp(e.Left) || refsServiceApp(e.Right)
	case *OrExpr:
		return refsServiceApp(e.Left) || refsServiceApp(e.Right)
	case *PredExpr:
		return e.Kind == predApp
	}
	return false
}

// Set 为两阶段分桶指纹匹配器 (并发只读安全): 阶段一命中合入 Technologies 后再求值阶段二.
type Set struct {
	rev    string
	count  int
	stage1 bucket
	stage2 bucket
}

// CompileSet 编译规则集, 跳过语法无效的单条规则.
func CompileSet(rules []Rule) *Set {
	s := &Set{
		rev:    Revision(rules),
		stage1: newBucket(),
		stage2: newBucket(),
	}
	for i, r := range rules {
		if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.DSL) == "" {
			continue
		}
		expr, err := Parse(r.DSL)
		if err != nil || expr == nil {
			continue
		}
		cr := compiledRule{order: i, rule: r, expr: expr}
		s.count++
		if Stage(r.Category) == 1 && !refsServiceApp(expr) {
			s.stage1.add(cr)
		} else {
			s.stage2.add(cr)
		}
	}
	return s
}

func (s *Set) Revision() string {
	if s == nil {
		return ""
	}
	return s.rev
}

func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	return s.count
}

// Match 执行两阶段求值, 原地追加命中至 sub.Technologies 并按规则顺序返回命中名.
func (s *Set) Match(sub *Subject) []string {
	if s == nil || s.count == 0 || sub == nil {
		return nil
	}
	sub.prepare()
	var hits1 []compiledRule
	s.stage1.eval(sub, &hits1)
	slices.SortFunc(hits1, func(a, b compiledRule) int { return a.order - b.order })

	added := false
	seen := map[string]bool{}
	var out []string
	record := func(name string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		if !slices.Contains(sub.Technologies, name) {
			sub.Technologies = append(sub.Technologies, name)
			added = true
		}
	}
	for _, cr := range hits1 {
		record(cr.rule.Name)
	}
	if added {
		sub.refreshTechs()
	}

	var hits2 []compiledRule
	s.stage2.eval(sub, &hits2)
	slices.SortFunc(hits2, func(a, b compiledRule) int { return a.order - b.order })
	for _, cr := range hits2 {
		record(cr.rule.Name)
	}
	if len(hits2) > 0 {
		sub.refreshTechs()
	}
	return out
}
