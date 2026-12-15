package rule

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/joho/godotenv"
	"go.yaml.in/yaml/v3"
)

const (
	ProbeKindFileHarvest  = "file_harvest"
	ProbeKindFileSecret   = "file_secret"
	ProbeKindDBTable      = "db_table"
	ProbeKindBucketObject = "bucket_object"
	ProbeKindHostConfig   = "host_config"
	ProbeKindHostFact     = "host_fact"

	DefaultHarvestMaxBytes int64 = 256 << 10
	MaxHarvestBytes        int64 = 256 << 10
)

var probeKinds = map[string]bool{
	ProbeKindFileHarvest:  true,
	ProbeKindFileSecret:   true,
	ProbeKindDBTable:      true,
	ProbeKindBucketObject: true,
	ProbeKindHostConfig:   true,
	ProbeKindHostFact:     true,
}

var probeCategories = map[string]bool{
	"credential": true,
	"config":     true,
	"cloud":      true,
	"database":   true,
	"storage":    true,
	"proxy":      true,
	"identity":   true,
	"finance":    true,
	"runtime":    true,
	"other":      true,
}

// HostFact 描述 host_fact 固定清单中的单个运行时/面板探测项 (Command/VersionFile/ProbePath 至少填一项, VersionRE 取首个捕获组).
type HostFact struct {
	Key         string `json:"key"`
	Command     string `json:"command,omitempty"`
	VersionFlag string `json:"version_flag,omitempty"`
	VersionRE   string `json:"version_re,omitempty"`
	VersionFile string `json:"version_file,omitempty"`
	ProbePath   string `json:"probe_path,omitempty"`
}

// versionFlagRE 限定 host_fact 版本参数为空白分隔的普通参数, 采集时逐项 shell 转义.
var versionFlagRE = regexp.MustCompile(`^[A-Za-z0-9_.=-]+( [A-Za-z0-9_.=-]+)*$`)

func ValidProbeKind(k string) bool     { return probeKinds[k] }
func ValidProbeCategory(c string) bool { return probeCategories[c] }

type ProbeRule struct {
	Key      string          `json:"key"`
	Name     string          `json:"name"`
	Kind     string          `json:"kind"`
	Category string          `json:"category"`
	Pattern  string          `json:"pattern,omitempty"`
	Spec     json.RawMessage `json:"spec,omitempty"`
}

type probeSpec struct {
	MaxBytes     int64               `json:"max_bytes,omitempty"`
	Globs        []string            `json:"globs,omitempty"`
	ResourceKind string              `json:"resource_kind,omitempty"`
	DefaultPort  int                 `json:"default_port,omitempty"`
	AddrKeys     []string            `json:"addr_keys,omitempty"`
	HostKeys     []string            `json:"host_keys,omitempty"`
	PortKeys     []string            `json:"port_keys,omitempty"`
	UserKeys     []string            `json:"user_keys,omitempty"`
	PassKeys     []string            `json:"pass_keys,omitempty"`
	ExtraKeys    map[string][]string `json:"extra_keys,omitempty"`
	Likes        []string            `json:"likes,omitempty"`
	// 下推为 S3 ListObjectsV2 Prefix
	Prefixes []string   `json:"prefixes,omitempty"`
	Facts    []HostFact `json:"facts,omitempty"`
}

func ProbeRevision(rules []ProbeRule) string {
	sorted := slices.Clone(rules)
	slices.SortFunc(sorted, func(a, b ProbeRule) int {
		if c := strings.Compare(a.Key, b.Key); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	h := sha256.New()
	for _, r := range sorted {
		specText := strings.TrimSpace(string(r.Spec))
		if specText == "" {
			specText = "{}"
		}
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\n",
			r.Key, r.Name, r.Kind, r.Category, strings.TrimSpace(r.Pattern), specText)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func ValidateProbeRule(r ProbeRule) error {
	if !ValidProbeKind(r.Kind) {
		return invalidf("probe rule kind %q is not supported", r.Kind)
	}
	if !ValidProbeCategory(r.Category) {
		return invalidf("probe rule category %q is not supported", r.Category)
	}
	var sp probeSpec
	if len(bytes.TrimSpace(r.Spec)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(r.Spec))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&sp); err != nil {
			return invalidf("probe rule spec: %v", err)
		}
	}
	for _, g := range sp.Globs {
		if !doublestar.ValidatePattern(g) {
			return invalidf("probe rule glob %q is invalid", g)
		}
	}
	pat := strings.TrimSpace(r.Pattern)
	if pat != "" {
		if len(pat) > maxDSLLength {
			return invalidf("probe rule pattern exceeds %d bytes", maxDSLLength)
		}
		if _, err := regexp.Compile(pat); err != nil {
			return invalidf("probe rule pattern is not valid RE2: %v", err)
		}
	}
	switch r.Kind {
	case ProbeKindFileHarvest:
		if pat == "" && len(sp.Globs) == 0 {
			return invalidf("file_harvest rule requires pattern or spec.globs")
		}
	case ProbeKindFileSecret:
		if sp.ResourceKind == "" {
			return invalidf("file_secret rule requires spec.resource_kind")
		}
		if pat == "" && len(sp.PassKeys) == 0 && len(sp.UserKeys) == 0 {
			return invalidf("file_secret rule requires pattern or spec key groups")
		}
	case ProbeKindDBTable:
		if pat == "" && len(sp.Likes) == 0 {
			return invalidf("db_table rule requires pattern or spec.likes")
		}
	case ProbeKindBucketObject, ProbeKindHostConfig:
		if pat == "" {
			return invalidf("%s rule requires pattern", r.Kind)
		}
	case ProbeKindHostFact:
		if len(sp.Facts) == 0 {
			return invalidf("host_fact rule requires spec.facts")
		}
		for _, f := range sp.Facts {
			if strings.TrimSpace(f.Key) == "" {
				return invalidf("host_fact fact requires key")
			}
			if f.Command == "" && f.VersionFile == "" && f.ProbePath == "" {
				return invalidf("host_fact fact %q requires command, version_file or probe_path", f.Key)
			}
			if f.VersionFlag != "" && !versionFlagRE.MatchString(f.VersionFlag) {
				return invalidf("host_fact fact %q version_flag must be plain arguments (letters, digits, -_.=)", f.Key)
			}
			if f.VersionRE != "" {
				if _, err := regexp.Compile(f.VersionRE); err != nil {
					return invalidf("host_fact fact %q version_re is not valid RE2: %v", f.Key, err)
				}
			}
		}
	}
	return nil
}

type ExtractedResource struct {
	RuleKey  string         `json:"rule_key"`
	Kind     string         `json:"kind"`
	Title    string         `json:"title,omitempty"`
	Address  string         `json:"address,omitempty"`
	Username string         `json:"username,omitempty"`
	Password string         `json:"password,omitempty"`
	Extra    map[string]any `json:"extra,omitempty"`
	// SourcePath 非空表示凭据读取自被探测主机环境, 回填据此将本机地址锚定到该主机; 对象存储/库行等外部来源须留空.
	SourcePath   string `json:"source_path,omitempty"`
	SourceMethod string `json:"source_method,omitempty"`
}

type DBTableHit struct {
	Schema         string   `json:"schema"`
	Table          string   `json:"table"`
	EstRows        int64    `json:"est_rows"`
	RuleKey        string   `json:"rule_key"`
	Category       string   `json:"category"`
	MatchedColumns []string `json:"matched_columns,omitempty"`
}

type BucketObjectHit struct {
	Bucket       string `json:"bucket"`
	Key          string `json:"key"`
	Size         int64  `json:"size"`
	LastModified string `json:"last_modified,omitempty"`
	RuleKey      string `json:"rule_key"`
	Category     string `json:"category"`
}

type HostConfigHit struct {
	Host         string `json:"host"`
	Port         int    `json:"port,omitempty"`
	IP           string `json:"ip,omitempty"`
	Relation     string `json:"relation,omitempty"`
	SourcePath   string `json:"source_path,omitempty"`
	SourceMethod string `json:"source_method"`
	RuleKey      string `json:"rule_key"`
}

type compiledProbeRule struct {
	rule ProbeRule
	re   *regexp.Regexp
	spec probeSpec
}

type ProbeSet struct {
	rev           string
	count         int
	fileHarvest   []compiledProbeRule
	fileSecret    []compiledProbeRule
	dbTable       []compiledProbeRule
	bucketObjects []compiledProbeRule
	hostConfigs   []compiledProbeRule
	hostFacts     []compiledProbeRule
	dbLikes       []string
}

// CompileProbeSet 编译探针规则集 (并发只读安全), 跳过无效规则.
func CompileProbeSet(rules []ProbeRule) *ProbeSet {
	ps := &ProbeSet{rev: ProbeRevision(rules)}
	seenLikes := map[string]bool{}
	dbRegexOnly := false
	for _, r := range rules {
		if err := ValidateProbeRule(r); err != nil {
			continue
		}
		var sp probeSpec
		if len(bytes.TrimSpace(r.Spec)) > 0 {
			_ = json.Unmarshal(r.Spec, &sp)
		}
		var re *regexp.Regexp
		if pat := strings.TrimSpace(r.Pattern); pat != "" {
			compiled, err := regexp.Compile(pat)
			if err != nil {
				continue
			}
			re = compiled
		}
		cr := compiledProbeRule{rule: r, re: re, spec: sp}
		ps.count++
		switch r.Kind {
		case ProbeKindFileHarvest:
			ps.fileHarvest = append(ps.fileHarvest, cr)
		case ProbeKindFileSecret:
			ps.fileSecret = append(ps.fileSecret, cr)
		case ProbeKindDBTable:
			ps.dbTable = append(ps.dbTable, cr)
			if len(sp.Likes) == 0 {
				dbRegexOnly = true
			}
			for _, lk := range sp.Likes {
				lk = strings.ToLower(strings.TrimSpace(lk))
				if lk != "" && !seenLikes[lk] {
					seenLikes[lk] = true
					ps.dbLikes = append(ps.dbLikes, lk)
				}
			}
		case ProbeKindBucketObject:
			ps.bucketObjects = append(ps.bucketObjects, cr)
		case ProbeKindHostConfig:
			ps.hostConfigs = append(ps.hostConfigs, cr)
		case ProbeKindHostFact:
			ps.hostFacts = append(ps.hostFacts, cr)
		}
	}
	if dbRegexOnly {
		// 仅含正则的 db_table 规则无法下推 LIKE, 全量列举 (受预算上限约束) 以免其余规则的 LIKE 筛掉其命中.
		ps.dbLikes = nil
	}
	return ps
}

func (ps *ProbeSet) Revision() string {
	if ps == nil {
		return ""
	}
	return ps.rev
}

func (ps *ProbeSet) Len() int {
	if ps == nil {
		return 0
	}
	return ps.count
}

var skipBinaryExts = map[string]bool{
	".so": true, ".a": true, ".o": true, ".bin": true, ".exe": true, ".dll": true, ".dylib": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".pdf": true,
	".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".zst": true, ".zip": true, ".tar": true, ".7z": true,
	".jar": true, ".war": true, ".class": true, ".pyc": true, ".whl": true, ".woff": true, ".woff2": true,
}

// ShouldHarvestFile 校验路径与大小是否命中 file_harvest 规则 (自动排除二进制扩展名).
func (ps *ProbeSet) ShouldHarvestFile(filePath string, size int64) (string, int64, bool) {
	if ps == nil || len(ps.fileHarvest) == 0 {
		return "", 0, false
	}
	clean := strings.TrimSpace(strings.ReplaceAll(filePath, "\\", "/"))
	if clean == "" {
		return "", 0, false
	}
	ext := strings.ToLower(path.Ext(clean))
	if skipBinaryExts[ext] {
		return "", 0, false
	}
	for _, cr := range ps.fileHarvest {
		limit := cr.spec.MaxBytes
		if limit <= 0 || limit > MaxHarvestBytes {
			limit = DefaultHarvestMaxBytes
		}
		if size > limit {
			continue
		}
		matched := cr.re != nil && cr.re.MatchString(clean)
		if !matched {
			for _, g := range cr.spec.Globs {
				if ok, _ := doublestar.Match(g, clean); ok {
					matched = true
					break
				}
			}
		}
		if matched {
			return cr.rule.Key, limit, true
		}
	}
	return "", 0, false
}

func (ps *ProbeSet) DBTableLikes() []string {
	if ps == nil {
		return nil
	}
	return slices.Clone(ps.dbLikes)
}

// RedisGlobs 将 db_table 的 SQL LIKE 模式转为 Redis SCAN MATCH glob.
func (ps *ProbeSet) RedisGlobs() []string {
	if ps == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, lk := range ps.dbLikes {
		g := strings.NewReplacer("%", "*", "_", "?").Replace(lk)
		if g == "" || g == "*" || seen[g] {
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	return out
}

func (ps *ProbeSet) BucketPrefixes() []string {
	if ps == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, cr := range ps.bucketObjects {
		for _, p := range cr.spec.Prefixes {
			p = strings.TrimSpace(p)
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func (ps *ProbeSet) HostFacts() []HostFact {
	if ps == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []HostFact
	for _, cr := range ps.hostFacts {
		for _, f := range cr.spec.Facts {
			k := strings.TrimSpace(f.Key)
			if k != "" && !seen[k] {
				seen[k] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// SSHEnvGrepPattern 从 file_secret 规则键组生成远程 grep -E 模式 (无可用键时回退默认敏感变量集合).
func (ps *ProbeSet) SSHEnvGrepPattern() string {
	if ps == nil || len(ps.fileSecret) == 0 {
		return `(?i)(PASS|SECRET|KEY|TOKEN|DSN|URL|HOST|USER|DB|REDIS|MONGO|MYSQL|PG|OSS|AWS|COS|MINIO)=`
	}
	words := map[string]bool{}
	for _, cr := range ps.fileSecret {
		for _, grp := range [][]string{cr.spec.UserKeys, cr.spec.PassKeys, cr.spec.AddrKeys, cr.spec.HostKeys} {
			for _, k := range grp {
				for _, w := range strings.Split(nonAlnumKeyRE.ReplaceAllString(strings.ToUpper(k), "_"), "_") {
					if len(w) >= 3 {
						words[w] = true
					}
				}
			}
		}
	}
	if len(words) == 0 {
		return `(?i)(PASS|SECRET|KEY|TOKEN|DSN|URL|HOST|USER|DB|REDIS|MONGO|MYSQL|PG|OSS|AWS|COS|MINIO)=`
	}
	list := make([]string, 0, len(words))
	for w := range words {
		list = append(list, w)
	}
	slices.Sort(list)
	return "(?i)(" + strings.Join(list, "|") + ")="
}

var systemDBSchemas = map[string]bool{
	"information_schema": true,
	"pg_catalog":         true,
	"pg_toast":           true,
	"mysql":              true,
	"performance_schema": true,
	"sys":                true,
	"admin":              true,
	"local":              true,
	"config":             true,
}

// MatchDBTable 过滤系统库后对表名与 columns 执行规则匹配, 任一命中即返回并记录 MatchedColumns.
func (ps *ProbeSet) MatchDBTable(schema, table string, estRows int64, columns []string) (DBTableHit, bool) {
	if ps == nil || len(ps.dbTable) == 0 {
		return DBTableHit{}, false
	}
	sLower := strings.ToLower(strings.TrimSpace(schema))
	if systemDBSchemas[sLower] {
		return DBTableHit{}, false
	}
	tClean := strings.TrimSpace(table)
	tLower := strings.ToLower(tClean)
	if tLower == "" {
		return DBTableHit{}, false
	}
	matchName := func(name string, cr compiledProbeRule) bool {
		if cr.re != nil {
			return cr.re.MatchString(name)
		}
		nl := strings.ToLower(name)
		for _, lk := range cr.spec.Likes {
			if matchSQLLike(nl, lk) {
				return true
			}
		}
		return false
	}
	for _, cr := range ps.dbTable {
		tableHit := matchName(tClean, cr)
		var matchedCols []string
		for _, col := range columns {
			col = strings.TrimSpace(col)
			if col != "" && matchName(col, cr) {
				matchedCols = append(matchedCols, col)
			}
		}
		if tableHit || len(matchedCols) > 0 {
			return DBTableHit{
				Schema:         strings.TrimSpace(schema),
				Table:          tClean,
				EstRows:        estRows,
				RuleKey:        cr.rule.Key,
				Category:       cr.rule.Category,
				MatchedColumns: matchedCols,
			}, true
		}
	}
	return DBTableHit{}, false
}

func matchSQLLike(s, likePat string) bool {
	glob := strings.NewReplacer("*", "", "%", "*", "_", "?").Replace(strings.ToLower(likePat))
	return matchGlob(s, glob)
}

func (ps *ProbeSet) MatchBucketObject(bucket, key string, size int64, lastModified string) (BucketObjectHit, bool) {
	if ps == nil || len(ps.bucketObjects) == 0 {
		return BucketObjectHit{}, false
	}
	k := strings.TrimSpace(key)
	if k == "" {
		return BucketObjectHit{}, false
	}
	for _, cr := range ps.bucketObjects {
		if cr.re != nil && cr.re.MatchString(k) {
			return BucketObjectHit{
				Bucket:       strings.TrimSpace(bucket),
				Key:          k,
				Size:         size,
				LastModified: strings.TrimSpace(lastModified),
				RuleKey:      cr.rule.Key,
				Category:     cr.rule.Category,
			}, true
		}
	}
	return BucketObjectHit{}, false
}

var domainCheckRE = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)+$`)

func validConfigDomain(raw string) (string, bool) {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if d == "" || d == "localhost" || strings.HasPrefix(d, "*.") || strings.Contains(d, "*") || len(d) > 253 {
		return "", false
	}
	if _, err := netip.ParseAddr(d); err == nil {
		return "", false
	}
	if !domainCheckRE.MatchString(d) {
		return "", false
	}
	return d, true
}

func (ps *ProbeSet) ExtractHostConfigs(sourcePath, content string) []HostConfigHit {
	if ps == nil || len(ps.hostConfigs) == 0 || strings.TrimSpace(content) == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []HostConfigHit
	method := SourceMethodProxyConfig
	if strings.HasSuffix(sourcePath, "/hosts") || sourcePath == "/etc/hosts" {
		method = SourceMethodHostsFile
	}
	add := func(h HostConfigHit) {
		key := fmt.Sprintf("%s|%d|%s|%s", h.Host, h.Port, h.IP, h.Relation)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, h)
	}

	for _, cr := range ps.hostConfigs {
		if cr.re == nil {
			continue
		}
		names := cr.re.SubexpNames()
		for _, m := range cr.re.FindAllStringSubmatch(content, -1) {
			groups := map[string]string{}
			for i, name := range names {
				if i > 0 && name != "" && i < len(m) {
					groups[name] = strings.TrimSpace(m[i])
				}
			}
			var mappedIP string
			if rawIP := groups["ip"]; rawIP != "" {
				if a, err := netip.ParseAddr(rawIP); err == nil && !a.IsLoopback() && !a.IsUnspecified() {
					mappedIP = a.Unmap().String()
				} else if err == nil && a.IsLoopback() {
					continue
				}
			}
			if rawDomains := groups["domains"]; rawDomains != "" {
				for _, tok := range strings.Fields(rawDomains) {
					d, ok := validConfigDomain(tok)
					if !ok {
						continue
					}
					rel := ""
					if mappedIP != "" {
						rel = "a"
					}
					add(HostConfigHit{
						Host:         d,
						IP:           mappedIP,
						Relation:     rel,
						SourcePath:   sourcePath,
						SourceMethod: method,
						RuleKey:      cr.rule.Key,
					})
				}
			}
			if up := groups["upstream"]; up != "" {
				h, pStr, err := net.SplitHostPort(up)
				var port int
				if err == nil {
					port, _ = strconv.Atoi(pStr)
				} else {
					h = up
				}
				h = strings.Trim(h, "[]")
				if a, aerr := netip.ParseAddr(h); aerr == nil && !a.IsUnspecified() {
					add(HostConfigHit{
						Host:         a.Unmap().String(),
						Port:         port,
						SourcePath:   sourcePath,
						SourceMethod: method,
						RuleKey:      cr.rule.Key,
					})
				} else if d, ok := validConfigDomain(h); ok {
					add(HostConfigHit{
						Host:         d,
						Port:         port,
						SourcePath:   sourcePath,
						SourceMethod: method,
						RuleKey:      cr.rule.Key,
					})
				}
			}
		}
	}
	return out
}

var placeholderValues = map[string]bool{
	"": true, "null": true, "nil": true, "none": true, "true": true, "false": true,
	"changeme": true, "change_me": true, "change-me": true,
	"your_password": true, "your-password": true, "your_secret": true, "your-secret": true,
	"your_api_key": true, "your-api-key": true, "your_access_key": true,
	"replace_me": true, "replaceme": true, "example": true, "sample": true,
	"todo": true, "tbd": true, "xxx": true, "xxxx": true, "******": true, "***": true,
	"akiaiosfodnn7example":                     true,
	"wjalrxutnfemi/k7mdeng/bpxrficyexamplekey": true,
}

func isPlaceholderSecret(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 16384 {
		return true
	}
	lower := strings.ToLower(s)
	if placeholderValues[lower] {
		return true
	}
	if (strings.HasPrefix(s, "${") && strings.HasSuffix(s, "}")) ||
		(strings.HasPrefix(s, "{{") && strings.HasSuffix(s, "}}")) ||
		(strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">")) ||
		strings.HasPrefix(s, "$(") {
		return true
	}
	if strings.Contains(lower, "example") && (strings.Contains(lower, "key") || strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "token")) {
		return true
	}
	return false
}

// 提取资源的固定来源方法 (resources.source_method 取值, 控制台按键翻译); 会话写入的来源方法为自由文本.
const (
	SourceMethodConfigFile   = "config_file"
	SourceMethodProcessEnv   = "process_env"
	SourceMethodShellHistory = "shell_history"
	SourceMethodContainerEnv = "container_env"
)

// 配置文件里提取主机的来源方法 (hosts.source_method 取值, 控制台按键翻译): 反向代理配置与 hosts 静态解析.
const (
	SourceMethodProxyConfig = "proxy_config"
	SourceMethodHostsFile   = "hosts_file"
)

func (ps *ProbeSet) ExtractSecrets(sourcePath, sourceMethod, content string) []ExtractedResource {
	if ps == nil || len(ps.fileSecret) == 0 || strings.TrimSpace(content) == "" {
		return nil
	}
	if sourceMethod == "" {
		sourceMethod = SourceMethodConfigFile
	}
	seen := map[string]bool{}
	var out []ExtractedResource
	emit := func(c ExtractedResource) {
		c.Kind = strings.ToLower(strings.TrimSpace(c.Kind))
		c.Address = strings.TrimSpace(c.Address)
		c.Username = strings.TrimSpace(c.Username)
		c.Password = strings.TrimSpace(c.Password)
		if c.Kind == "" || isPlaceholderSecret(c.Password) {
			return
		}
		if c.Username != "" && isPlaceholderSecret(c.Username) {
			return
		}
		if len(c.Extra) == 0 {
			c.Extra = nil
		}
		c.SourcePath = sourcePath
		c.SourceMethod = sourceMethod
		dedup := fmt.Sprintf("%s\x00%s\x00%s\x00%s", c.Kind, c.Address, c.Username, c.Password)
		if seen[dedup] {
			return
		}
		seen[dedup] = true
		out = append(out, c)
	}

	base := path.Base(strings.ReplaceAll(sourcePath, "\\", "/"))
	switch base {
	case ".pgpass":
		for _, c := range parsePgpass(content) {
			emit(c)
		}
	case ".git-credentials":
		for _, c := range parseGitCredentials(content) {
			emit(c)
		}
	}

	blocks := parseStructuredBlocks(sourcePath, content)
	for _, blk := range blocks {
		if jdbcResource, ok := extractJDBCFromBlock(blk); ok {
			emit(jdbcResource)
			continue
		}
		for _, cr := range ps.fileSecret {
			if c, ok := evalSecretBlock(cr, blk); ok {
				emit(c)
			}
		}
	}

	for _, cr := range ps.fileSecret {
		if cr.re == nil {
			continue
		}
		names := cr.re.SubexpNames()
		for _, m := range cr.re.FindAllStringSubmatchIndex(content, -1) {
			groups := map[string]string{}
			for i, name := range names {
				if i > 0 && name != "" && 2*i+1 < len(m) && m[2*i] >= 0 {
					groups[name] = content[m[2*i]:m[2*i+1]]
				}
			}
			c := ExtractedResource{
				RuleKey:  cr.rule.Key,
				Kind:     cr.spec.ResourceKind,
				Address:  groups["address"],
				Username: groups["username"],
				Password: groups["password"],
			}
			if c.Password == "" && c.Username != "" && (c.Kind == "aws" || c.Kind == "alibaba-cloud" || c.Kind == "tencent-cloud") {
				c.Password = findNearbyCloudSecret(content, m[0], m[1], cr.spec.PassKeys)
			}
			extra := map[string]any{}
			for _, k := range []string{"database", "db", "auth_source", "region", "bucket"} {
				if v := strings.TrimSpace(groups[k]); v != "" {
					extra[k] = v
				}
			}
			if len(extra) > 0 {
				c.Extra = extra
			}
			if c.Address != "" && cr.spec.DefaultPort > 0 && !strings.HasPrefix(c.Address, "unix://") {
				if _, _, err := net.SplitHostPort(c.Address); err != nil && !strings.Contains(c.Address, "://") {
					c.Address = net.JoinHostPort(strings.Trim(c.Address, "[]"), strconv.Itoa(cr.spec.DefaultPort))
				}
			}
			emit(c)
		}
	}
	return out
}

func evalSecretBlock(cr compiledProbeRule, blk map[string]string) (ExtractedResource, bool) {
	sp := cr.spec
	if len(sp.PassKeys) == 0 {
		return ExtractedResource{}, false
	}
	pass := pickBlockVal(blk, sp.PassKeys)
	if pass == "" || isPlaceholderSecret(pass) {
		return ExtractedResource{}, false
	}
	user := pickBlockVal(blk, sp.UserKeys)
	if len(sp.UserKeys) > 0 && user == "" && (sp.ResourceKind == "aws" || sp.ResourceKind == "alibaba-cloud" || sp.ResourceKind == "tencent-cloud" || sp.ResourceKind == "s3") {
		return ExtractedResource{}, false
	}
	addr := pickBlockVal(blk, sp.AddrKeys)
	if addr == "" && len(sp.HostKeys) > 0 {
		host := pickBlockVal(blk, sp.HostKeys)
		if sock := pickBlockVal(blk, []string{"socket", "unix_socket"}); sock != "" && strings.HasPrefix(sock, "/") {
			addr = "unix://" + sock
		} else if host != "" {
			port := pickBlockVal(blk, sp.PortKeys)
			if port == "" && sp.DefaultPort > 0 {
				port = strconv.Itoa(sp.DefaultPort)
			}
			if port != "" {
				if _, _, err := net.SplitHostPort(host); err != nil {
					addr = net.JoinHostPort(strings.Trim(host, "[]"), port)
				} else {
					addr = host
				}
			} else {
				addr = host
			}
		}
	}
	// 数据库规则要求块内同时存在地址或用户名, 避免通用 password 字段误归类.
	if (sp.ResourceKind == "mysql" || sp.ResourceKind == "postgresql" || sp.ResourceKind == "redis" || sp.ResourceKind == "mongodb") && addr == "" && user == "" {
		return ExtractedResource{}, false
	}
	if sp.ResourceKind == "s3" && addr == "" {
		return ExtractedResource{}, false
	}
	extra := map[string]any{}
	for outKey, candidates := range sp.ExtraKeys {
		if v := pickBlockVal(blk, candidates); v != "" && !isPlaceholderSecret(v) {
			extra[outKey] = v
		}
	}
	return ExtractedResource{
		RuleKey:  cr.rule.Key,
		Kind:     sp.ResourceKind,
		Address:  addr,
		Username: user,
		Password: pass,
		Extra:    extra,
	}, true
}

func pickBlockVal(blk map[string]string, keys []string) string {
	for _, k := range keys {
		kl := normKey(k)
		if v, ok := blk[kl]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var nonAlnumKeyRE = regexp.MustCompile(`[^a-z0-9]+`)

func normKey(k string) string {
	return strings.Trim(nonAlnumKeyRE.ReplaceAllString(strings.ToLower(strings.TrimSpace(k)), "_"), "_")
}

func parseStructuredBlocks(sourcePath, content string) []map[string]string {
	ext := strings.ToLower(path.Ext(sourcePath))
	base := strings.ToLower(path.Base(sourcePath))

	switch {
	case ext == ".json" || strings.HasSuffix(base, ".credential"):
		var raw any
		if json.Unmarshal([]byte(content), &raw) == nil {
			if blocks := flattenNestedBlocks(raw); len(blocks) > 0 {
				return blocks
			}
		}
	case ext == ".yml" || ext == ".yaml":
		var raw any
		if yaml.Unmarshal([]byte(content), &raw) == nil {
			if blocks := flattenNestedBlocks(raw); len(blocks) > 0 {
				return blocks
			}
		}
	case ext == ".ini" || ext == ".cnf" || ext == ".conf" || base == "credentials" || base == "config":
		if strings.Contains(content, "[") && strings.Contains(content, "]") {
			if blocks := parseINIBlocks(content); len(blocks) > 0 {
				return blocks
			}
		}
	}

	// KEY=VALUE 文本同时保留整块并按前缀 (如 ORDER_DB_HOST -> db_host) 拆分子块, 避免多库凭据互串.
	kv, err := godotenv.Unmarshal(content)
	if err != nil || len(kv) == 0 {
		kv = parseLooseKV(content)
	}
	if len(kv) == 0 {
		return nil
	}
	root := map[string]string{}
	prefixed := map[string]map[string]string{}
	knownRoots := []string{"aws_", "alibaba_", "aliyun_", "oss_", "tencentcloud_", "qcloud_", "cos_", "s3_", "minio_", "mysql_", "postgres_", "pg_", "redis_", "mongo_", "mongodb_", "db_", "openai_", "anthropic_"}
	for k, v := range kv {
		nk := normKey(k)
		v = strings.TrimSpace(v)
		if nk == "" || v == "" {
			continue
		}
		root[nk] = v
		for _, kr := range knownRoots {
			if idx := strings.Index(nk, "_"+kr); idx > 0 {
				pfx := nk[:idx]
				sub := nk[idx+1:]
				if prefixed[pfx] == nil {
					prefixed[pfx] = map[string]string{}
				}
				prefixed[pfx][sub] = v
			}
		}
	}
	out := make([]map[string]string, 0, 1+len(prefixed))
	for _, sub := range prefixed {
		out = append(out, sub)
	}
	out = append(out, root)
	return out
}

func flattenNestedBlocks(node any) []map[string]string {
	var blocks []map[string]string
	var walk func(prefix string, cur any)
	walk = func(prefix string, cur any) {
		switch m := cur.(type) {
		case map[string]any:
			local := map[string]string{}
			// Docker Compose environment 支持 ["KEY=VAL"] 数组写法.
			if envList, ok := m["environment"].([]any); ok {
				envBlk := map[string]string{}
				for _, item := range envList {
					if s, ok := item.(string); ok {
						if k, v, found := strings.Cut(s, "="); found {
							envBlk[normKey(k)] = strings.TrimSpace(v)
						}
					}
				}
				if len(envBlk) > 0 {
					blocks = append(blocks, envBlk)
				}
			}
			for k, v := range m {
				nk := normKey(k)
				switch tv := v.(type) {
				case string:
					local[nk] = tv
					if prefix != "" {
						local[prefix+"_"+nk] = tv
					}
				case int, int64, float64, bool:
					s := fmt.Sprint(tv)
					local[nk] = s
					if prefix != "" {
						local[prefix+"_"+nk] = s
					}
				default:
					nextPrefix := nk
					if prefix != "" {
						nextPrefix = prefix + "_" + nk
					}
					walk(nextPrefix, v)
				}
			}
			if len(local) > 0 {
				enrichCommonShortKeys(prefix, local)
				blocks = append(blocks, local)
			}
		case []any:
			for _, item := range m {
				walk(prefix, item)
			}
		}
	}
	walk("", node)
	return blocks
}

func enrichCommonShortKeys(prefix string, local map[string]string) {
	p := strings.ToLower(prefix)
	mapShort := func(targetPrefix string) {
		for _, pair := range [][2]string{
			{"host", targetPrefix + "_host"},
			{"port", targetPrefix + "_port"},
			{"user", targetPrefix + "_user"},
			{"username", targetPrefix + "_username"},
			{"password", targetPrefix + "_password"},
			{"pass", targetPrefix + "_pass"},
			{"database", targetPrefix + "_database"},
			{"db", targetPrefix + "_db"},
			{"endpoint", targetPrefix + "_endpoint"},
			{"bucket", targetPrefix + "_bucket"},
			{"region", targetPrefix + "_region"},
		} {
			if v, ok := local[pair[0]]; ok && local[pair[1]] == "" {
				local[pair[1]] = v
			}
		}
	}
	switch {
	case strings.Contains(p, "mysql") || strings.HasSuffix(p, "_db") || p == "db" || strings.Contains(p, "database"):
		mapShort("mysql")
	case strings.Contains(p, "postgres") || strings.Contains(p, "pgsql"):
		mapShort("postgres")
	case strings.Contains(p, "redis"):
		mapShort("redis")
	case strings.Contains(p, "mongo"):
		mapShort("mongo")
	case strings.Contains(p, "minio") || strings.Contains(p, "s3") || strings.Contains(p, "oss"):
		mapShort("s3")
	}
}

func parseINIBlocks(content string) []map[string]string {
	var blocks []map[string]string
	cur := map[string]string{}
	sec := ""
	flush := func() {
		if len(cur) > 0 {
			enrichCommonShortKeys(sec, cur)
			if sec == "client" || sec == "mysqld" {
				enrichCommonShortKeys("mysql", cur)
			}
			blocks = append(blocks, cur)
			cur = map[string]string{}
		}
	}
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			sec = normKey(line[1 : len(line)-1])
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			cur[normKey(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	flush()
	return blocks
}

func parseLooseKV(content string) map[string]string {
	out := map[string]string{}
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rawLine), "export "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			nk := normKey(k)
			if nk != "" {
				out[nk] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	return out
}

func extractJDBCFromBlock(blk map[string]string) (ExtractedResource, bool) {
	var rawURL string
	for k, v := range blk {
		if strings.HasSuffix(k, "url") && strings.HasPrefix(strings.TrimSpace(v), "jdbc:") {
			rawURL = strings.TrimPrefix(strings.TrimSpace(v), "jdbc:")
			break
		}
	}
	if rawURL == "" {
		return ExtractedResource{}, false
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ExtractedResource{}, false
	}
	var tp string
	var defPort int
	switch strings.ToLower(u.Scheme) {
	case "mysql", "mariadb":
		tp, defPort = "mysql", 3306
	case "postgresql", "postgres":
		tp, defPort = "postgresql", 5432
	default:
		return ExtractedResource{}, false
	}
	user := pickBlockVal(blk, []string{"username", "user", "spring_datasource_username"})
	pass := pickBlockVal(blk, []string{"password", "pass", "spring_datasource_password"})
	if u.User != nil {
		if u.User.Username() != "" {
			user = u.User.Username()
		}
		if p, ok := u.User.Password(); ok && p != "" {
			pass = p
		}
	}
	if isPlaceholderSecret(pass) {
		return ExtractedResource{}, false
	}
	addr := u.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), strconv.Itoa(defPort))
	}
	var extra map[string]any
	if dbName := strings.Trim(u.Path, "/"); dbName != "" {
		extra = map[string]any{"database": dbName}
	}
	return ExtractedResource{
		RuleKey:  "jdbc-datasource",
		Kind:     tp,
		Address:  addr,
		Username: user,
		Password: pass,
		Extra:    extra,
	}, true
}

func parsePgpass(content string) []ExtractedResource {
	var out []ExtractedResource
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ":", 5)
		if len(parts) != 5 || isPlaceholderSecret(parts[4]) {
			continue
		}
		host, port, db, user, pass := parts[0], parts[1], parts[2], parts[3], parts[4]
		if host == "*" || host == "" {
			host = "127.0.0.1"
		}
		if port == "*" || port == "" {
			port = "5432"
		}
		var extra map[string]any
		if db != "" && db != "*" {
			extra = map[string]any{"database": db}
		}
		out = append(out, ExtractedResource{
			RuleKey:  "pgpass",
			Kind:     "postgresql",
			Address:  net.JoinHostPort(host, port),
			Username: user,
			Password: pass,
			Extra:    extra,
		})
	}
	return out
}

func parseGitCredentials(content string) []ExtractedResource {
	var out []ExtractedResource
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || u.User == nil || u.Host == "" {
			continue
		}
		pw, ok := u.User.Password()
		if !ok || isPlaceholderSecret(pw) {
			continue
		}
		out = append(out, ExtractedResource{
			RuleKey:  "git-credentials",
			Kind:     "other",
			Title:    "Git credential (" + u.Host + ")",
			Address:  u.Scheme + "://" + u.Host,
			Username: u.User.Username(),
			Password: pw,
		})
	}
	return out
}

var nearbySecretAssignRE = regexp.MustCompile(`(?i)(?:secret|key)[A-Za-z0-9_.-]*\s*[:=]\s*["']?([A-Za-z0-9/+=_-]{24,64})["']?`)

func findNearbyCloudSecret(content string, start, end int, passKeys []string) string {
	lo := max(0, start-256)
	hi := min(len(content), end+512)
	window := content[lo:hi]
	for _, m := range nearbySecretAssignRE.FindAllStringSubmatch(window, -1) {
		cand := strings.TrimSpace(m[1])
		if strings.HasPrefix(cand, "AKIA") || strings.HasPrefix(cand, "ASIA") || strings.HasPrefix(cand, "LTAI") || strings.HasPrefix(cand, "AKID") {
			continue
		}
		if !isPlaceholderSecret(cand) {
			return cand
		}
	}
	_ = passKeys
	return ""
}

// DefaultProbeRules 返回与数据库迁移基线一致的默认探针规则集, 供单测与离线求值使用.
func DefaultProbeRules() []ProbeRule {
	return []ProbeRule{
		{Key: "harvest-dotenv", Name: "Dotenv Files", Kind: ProbeKindFileHarvest, Category: "config", Pattern: `(^|/)\.env(\.[A-Za-z0-9_.-]+)?$`, Spec: json.RawMessage(`{"max_bytes":262144}`)},
		{Key: "harvest-app-config", Name: "App Config Files", Kind: ProbeKindFileHarvest, Category: "config", Pattern: `(^|/)(config|application|bootstrap|database|redis|settings|conf|secrets|credentials)(-[A-Za-z0-9_]+)?\.(ya?ml|json|ini|cnf|conf|toml|properties)$`, Spec: json.RawMessage(`{"max_bytes":262144}`)},
		{Key: "harvest-compose", Name: "Compose Manifests", Kind: ProbeKindFileHarvest, Category: "config", Pattern: `(^|/)(docker-)?compose(\.[A-Za-z0-9_.-]+)?\.ya?ml$`, Spec: json.RawMessage(`{"max_bytes":262144}`)},
		{Key: "harvest-home-creds", Name: "Home CLI Credentials", Kind: ProbeKindFileHarvest, Category: "cloud", Pattern: `(^|/)(\.aws/credentials|\.aliyun/config\.json|\.tccli/[A-Za-z0-9_.-]+\.credential|\.kube/config|\.docker/config\.json|\.git-credentials|\.my\.cnf|\.pgpass|\.ssh/id_(rsa|ed25519|ecdsa))$`, Spec: json.RawMessage(`{"max_bytes":262144}`)},
		{Key: "secret-aws-ak", Name: "AWS Access Key Pair", Kind: ProbeKindFileSecret, Category: "cloud", Pattern: `\b(?P<username>(?:AKIA|ASIA)[0-9A-Z]{16})\b`, Spec: json.RawMessage(`{"resource_kind":"aws","user_keys":["aws_access_key_id","access_key_id"],"pass_keys":["aws_secret_access_key","secret_access_key"],"extra_keys":{"region":["aws_default_region","aws_region"],"session_token":["aws_session_token"]}}`)},
		{Key: "secret-aliyun-ak", Name: "Alibaba Cloud AccessKey", Kind: ProbeKindFileSecret, Category: "cloud", Pattern: `\b(?P<username>LTAI[0-9A-Za-z]{12,24})\b`, Spec: json.RawMessage(`{"resource_kind":"alibaba-cloud","user_keys":["alibaba_cloud_access_key_id","aliyun_access_key_id","oss_access_key_id","accesskeyid"],"pass_keys":["alibaba_cloud_access_key_secret","aliyun_access_key_secret","oss_access_key_secret","accesskeysecret"],"extra_keys":{"region":["aliyun_region","oss_region"],"session_token":["aliyun_sts_token","security_token"]}}`)},
		{Key: "secret-tencent-ak", Name: "Tencent Cloud SecretId", Kind: ProbeKindFileSecret, Category: "cloud", Pattern: `\b(?P<username>AKID[0-9A-Za-z]{13,36})\b`, Spec: json.RawMessage(`{"resource_kind":"tencent-cloud","user_keys":["tencentcloud_secret_id","qcloud_secret_id","cos_secret_id","secretid"],"pass_keys":["tencentcloud_secret_key","qcloud_secret_key","cos_secret_key","secretkey"],"extra_keys":{"region":["tencentcloud_region","cos_region"],"session_token":["tencentcloud_token"]}}`)},
		{Key: "secret-s3-compat", Name: "S3 Object Storage Key", Kind: ProbeKindFileSecret, Category: "storage", Spec: json.RawMessage(`{"resource_kind":"s3","addr_keys":["s3_endpoint","minio_endpoint","oss_endpoint","r2_endpoint"],"user_keys":["s3_access_key","minio_root_user","minio_access_key"],"pass_keys":["s3_secret_key","minio_root_password","minio_secret_key"],"extra_keys":{"bucket":["s3_bucket","minio_bucket"],"region":["s3_region"]}}`)},
		{Key: "secret-mysql", Name: "MySQL Connection", Kind: ProbeKindFileSecret, Category: "database", Pattern: `\bmysql://(?P<username>[^:@/\s]+):(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<database>[^?#\s]+))?`, Spec: json.RawMessage(`{"resource_kind":"mysql","default_port":3306,"host_keys":["mysql_host","db_host"],"port_keys":["mysql_port","db_port"],"user_keys":["mysql_user","mysql_username","db_user","db_username"],"pass_keys":["mysql_password","mysql_pass","mysql_pwd","db_password","db_pass"],"extra_keys":{"database":["mysql_database","mysql_db","db_name","db_database"]}}`)},
		{Key: "secret-postgresql", Name: "PostgreSQL Connection", Kind: ProbeKindFileSecret, Category: "database", Pattern: `\bpostgres(?:ql)?://(?P<username>[^:@/\s]+):(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<database>[^?#\s]+))?`, Spec: json.RawMessage(`{"resource_kind":"postgresql","default_port":5432,"host_keys":["postgres_host","pg_host","pghost"],"port_keys":["postgres_port","pg_port","pgport"],"user_keys":["postgres_user","pg_user","pguser"],"pass_keys":["postgres_password","pg_password","pgpassword"],"extra_keys":{"database":["postgres_db","pg_database","pgdatabase"],"sslmode":["pgsslmode","postgres_sslmode"]}}`)},
		{Key: "secret-redis", Name: "Redis Connection", Kind: ProbeKindFileSecret, Category: "database", Pattern: `\brediss?://(?:(?P<username>[^:@/\s]*):)?(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<db>[0-9]+))?`, Spec: json.RawMessage(`{"resource_kind":"redis","default_port":6379,"host_keys":["redis_host"],"port_keys":["redis_port"],"user_keys":["redis_user","redis_username"],"pass_keys":["redis_password","redis_pass","redis_auth"],"extra_keys":{"db":["redis_db"]}}`)},
		{Key: "secret-mongodb", Name: "MongoDB Connection", Kind: ProbeKindFileSecret, Category: "database", Pattern: `\bmongodb(?:\+srv)?://(?P<username>[^:@/\s]+):(?P<password>[^\s/]+)@(?P<address>[A-Za-z0-9._:\[\]-]+)(?:/(?P<auth_source>[^?#\s]+))?`, Spec: json.RawMessage(`{"resource_kind":"mongodb","default_port":27017,"host_keys":["mongo_host","mongodb_host"],"port_keys":["mongo_port","mongodb_port"],"user_keys":["mongo_user","mongodb_user","mongo_initdb_root_username"],"pass_keys":["mongo_password","mongodb_password","mongo_initdb_root_password"]}`)},
		{Key: "secret-openai", Name: "OpenAI API Key", Kind: ProbeKindFileSecret, Category: "credential", Pattern: `\b(?P<password>sk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{24,})\b`, Spec: json.RawMessage(`{"resource_kind":"openai","addr_keys":["openai_base_url","openai_api_base"],"pass_keys":["openai_api_key"]}`)},
		{Key: "secret-anthropic", Name: "Anthropic API Key", Kind: ProbeKindFileSecret, Category: "credential", Pattern: `\b(?P<password>sk-ant-[A-Za-z0-9_-]{24,})\b`, Spec: json.RawMessage(`{"resource_kind":"anthropic","addr_keys":["anthropic_base_url"],"pass_keys":["anthropic_api_key"]}`)},
		{Key: "secret-ssh-private-key", Name: "SSH Private Key", Kind: ProbeKindFileSecret, Category: "credential", Pattern: `(?s)(?P<password>-----BEGIN (?:OPENSSH|RSA|EC|DSA) PRIVATE KEY-----.+?-----END (?:OPENSSH|RSA|EC|DSA) PRIVATE KEY-----)`, Spec: json.RawMessage(`{"resource_kind":"ssh"}`)},
		{Key: "db-identity-tables", Name: "Identity & Auth Tables", Kind: ProbeKindDBTable, Category: "identity", Pattern: `(?i)(^|_)(users?|accounts?|admins?|members?|staff|employees?|roles?|oauth|tokens?|sessions?|sso|ldap)(_|$)`, Spec: json.RawMessage(`{"likes":["%user%","%account%","%admin%","%member%","%staff%","%token%","%oauth%","%session%"]}`)},
		{Key: "db-secret-tables", Name: "Credential & Config Tables", Kind: ProbeKindDBTable, Category: "credential", Pattern: `(?i)(^|_)(secrets?|credentials?|api_keys?|access_keys?|keys?|configs?|settings?|sys_config)(_|$)`, Spec: json.RawMessage(`{"likes":["%secret%","%credential%","%api_key%","%access_key%","%config%","%setting%"]}`)},
		{Key: "db-pii-finance-tables", Name: "PII & Financial Tables", Kind: ProbeKindDBTable, Category: "finance", Pattern: `(?i)(^|_)(customers?|kyc|id_cards?|passports?|phones?|mobiles?|orders?|payments?|wallets?|invoices?|billings?|salaries?)(_|$)`, Spec: json.RawMessage(`{"likes":["%customer%","%kyc%","%id_card%","%phone%","%mobile%","%order%","%payment%","%wallet%","%invoice%","%salary%"]}`)},
		{Key: "bucket-sensitive-archive", Name: "Database Dump & Archive", Kind: ProbeKindBucketObject, Category: "database", Pattern: `(?i)\.(sql|sql\.gz|dump|bak|tar\.gz|tgz|zip|7z|rar|mdb|sqlite3?)$`, Spec: json.RawMessage(`{"prefixes":["backup/","backups/","dump/","dumps/","db/"]}`)},
		{Key: "bucket-secret-config", Name: "Exposed Env & Key Objects", Kind: ProbeKindBucketObject, Category: "credential", Pattern: `(?i)(^|/)(\.env(\.[A-Za-z0-9_.-]+)?|id_rsa|id_ed25519|kubeconfig|credentials\.json|terraform\.tfstate|\.git/config|config\.(ya?ml|json))$`, Spec: json.RawMessage(`{"prefixes":[".env",".git/","id_rsa","id_ed25519","kubeconfig","credentials.json","terraform.tfstate","config."]}`)},
		{Key: "host-nginx-vhost", Name: "Nginx Server & Upstream", Kind: ProbeKindHostConfig, Category: "proxy", Pattern: `(?:\bserver_name\s+(?P<domains>[^;#{}]+);|\bproxy_pass\s+https?://(?P<upstream>[^;/\s{}]+))`},
		{Key: "host-etc-hosts", Name: "Static Hosts Mapping", Kind: ProbeKindHostConfig, Category: "proxy", Pattern: `(?m)^\s*(?P<ip>(?:[0-9]{1,3}\.){3}[0-9]{1,3})\s+(?P<domains>[^#\r\n]+)`},
		{Key: "host-known-hosts", Name: "SSH Known Hosts", Kind: ProbeKindHostConfig, Category: "proxy", Pattern: `(?m)^\s*(?P<domains>[A-Za-z0-9.*_-]+(?:\.[A-Za-z0-9.*_-]+)+)[\s,]`},
		{Key: "host-ssh-config", Name: "SSH Config Targets", Kind: ProbeKindHostConfig, Category: "proxy", Pattern: `(?mi)^\s*host\s+(?P<domains>[^*?\r\n]+)$`},
		{Key: "runtime-common", Name: "Runtime & Panel Facts", Kind: ProbeKindHostFact, Category: "runtime", Spec: json.RawMessage(`{"facts":[
			{"key":"python3","command":"python3","version_flag":"--version","version_re":"Python ([0-9.]+)"},
			{"key":"node","command":"node","version_flag":"--version","version_re":"v([0-9.]+)"},
			{"key":"php","command":"php","version_flag":"-v","version_re":"PHP ([0-9.]+)"},
			{"key":"java","command":"java","version_flag":"-version","version_re":"\"([0-9._]+)\""},
			{"key":"go","command":"go","version_flag":"version","version_re":"go([0-9.]+)"},
			{"key":"ruby","command":"ruby","version_flag":"--version","version_re":"ruby ([0-9.]+)"},
			{"key":"docker","command":"docker","version_flag":"--version","version_re":"version ([0-9.]+)"},
			{"key":"bt-panel","version_file":"/www/server/panel/class/common.py","probe_path":"/www/server/panel"},
			{"key":"1panel","probe_path":"/opt/1panel"}
		]}`)},
	}
}
