package arch

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// retiredAssistantName 是内置助手的旧名字 (现在是 agent, 见 @docs/glossary.md): 不分大小写, 出现在名字的任何部分都算.
const retiredAssistantName = "argus"

// TestNoLegacyNamesOrRawEnviron 守护已废弃概念命名与进程环境隔离纪律.
func TestNoLegacyNamesOrRawEnviron(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..", "..")
	banned := []string{
		"packages/plugin-ui",
		"/api/v1/subjects",
		"/api/v1/orgs",
		"/api/v1/dns-records",
		"/api/v1/arsenal",
		"internal/org",
		"internal/ledger",
		"internal/mcpserver",
		"dns_records",
		"web_properties",
		"ledger_asset_query",
		"probe_jobs",
		"asset_rows",
		"rotation_status",
		"nkey",
		"family_key",
		"asset.org_id",
		"scope_rules",
		"/scope-rules",
		"ScopeRule",
		"InScope",
		"ScopePolicyBadge",
		"ScopeInfo",
		"ScopeInput",
		"HostScope",
		"ScopeOrigin",
		"ScopeOriginBadge",
		"hosts_in_scope",
		"credential_env",
		"CredentialEnv",
		"ocellus__credential_value",
		"header_env",
		"HeaderEnv",
		"env_declared",
		"credential_title",
		"SurveyNode",
		"survey node",
		"survey nodes",
		"Survey node",
		"Survey nodes",
		"Survey Node",
		"Survey Nodes",
		"测绘节点",
		"survey-settings",
		"SurveySettings",
		"surveySettings",
		"Survey Config",
		// 统一写模型 (流水, 投递, 闸门) 退役的名字.
		"ocellus-sync",
		"bridge.changed",
		"network.unassigned",
		"NodeBridgeIsDefault",
		"SyncNodeAutoBridge",
		"OnNodeRevoked",
		"EnsureHostInScope",
		"hook.Bridge",
		"host.excluded",
		"survey.excluded",
		"probe.excluded",
		"bridge.excluded",
		"browser.targetExcluded",
		"expkit.targetExcluded",
		"ErrTargetExcluded",
		"released_networks",
		"ReleasedNetwork",
		"draft_sha256",
		"target_network_name",
		// 凭据实体改名为资源 (credential -> resource) 退役的名字; 泛指的 credential (LLM, MCP, git 的密钥, 节点令牌,
		// SDK 与文件格式) 与探针规则的 credential 分类不在此列. 以 _ 结尾的是前缀.
		"/api/v1/credentials",
		"internal/credential",
		"pages/credentials",
		"credential-detail",
		"ocellus__credential_",
		"ocellus:credential",
		"credential.created",
		"credential.changed",
		"credential_id",
		"source_credential_id",
		"credential_kind",
		"credential_fingerprint",
		"credential_values",
		"KindCredential",
		"CredentialMeta",
		"CredentialView",
		"CredentialKind",
		"ExtractedCredential",
		"HopCredential",
		"CredentialBridgeSpec",
		// 工具按术语表动词改名 (get 读一条, upsert 按身份合并) 退役的名字.
		"ocellus__expkit_info",
		"ocellus__path_create",
		"ocellus__resource_create",
		"ocellus__fingerprint_intake_create",
		// Expkit 的旧缩写 OKE 退役的日志键与规则容器环境变量前缀 (现为 EXPKIT_).
		"oke_builtin_rules",
		"oke_rules",
		"OKE_",
		// Motive 的知识库改名为 library (knowledge -> library) 退役的名字; 泛指的 knowledge 不在此列. 以 _ 结尾的是前缀.
		"knowledge_",
		"motive__knowledge_",
		"knowledge.created",
		"knowledge.superseded",
		"knowledge.refuted",
		"knowledge.merged",
		"motive/knowledge",
		"\"knowledge\"",
		"`knowledge`",
		"knowledgeID",
		"knowledgeByID",
		"createKnowledge",
	}

	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repoRoot, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", "node_modules", "dist", "build", "tmp":
				return filepath.SkipDir
			}
			switch rel {
			case "deploy/bin", "deploy/web", "deploy/plugins", "deploy/browser", "deploy/runtime", "deploy/data":
				return filepath.SkipDir
			}
			return nil
		}
		// 迁移是不再改动的历史: 改名的迁移与它的测试本就要写出旧名字.
		if rel == "apps/server/internal/arch/naming_test.go" || rel == "pnpm-lock.yaml" || strings.HasPrefix(rel, "apps/server/runtime/internal/arch/") ||
			strings.Contains(rel, "/migrations/") || rel == "plugins/motive/test/migrations.test.js" {
			return nil
		}
		ext := filepath.Ext(path)
		switch ext {
		case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".py", ".sql", ".md", ".yaml", ".yml", ".json":
		default:
			if filepath.Base(path) != "Makefile" {
				return nil
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)
		for _, tok := range banned {
			if containsToken(text, tok) {
				t.Errorf("%s contains retired identifier %q", rel, tok)
			}
		}
		if strings.Contains(strings.ToLower(text), retiredAssistantName) {
			t.Errorf("%s mentions the retired assistant name %q; the built-in assistant is agent", rel, retiredAssistantName)
		}
		// Ocellus 领域的包禁止直接读取 os.Environ() (环境继承统一经 runtime/procenv.Inherited); 运行时由其自身守卫检查.
		// 节点程序自动更新后重新执行的是它自己 (同一个进程, 不是第三方进程), 保留完整的环境 (代理等), 不在此列.
		if strings.HasPrefix(rel, "apps/server/") && !strings.HasPrefix(rel, "apps/server/runtime/") && strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") &&
			rel != "apps/server/cmd/ocellus-node/restart_unix.go" {
			if strings.Contains(text, "os.Environ()") {
				t.Errorf("%s calls os.Environ() directly; use runtime/procenv.Inherited", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// containsToken 报告 text 里是否有以标识符边界隔开的 tok; tok 以 _ 结尾时只看左边界, 当前缀用.
func containsToken(text, tok string) bool {
	prefix := strings.HasSuffix(tok, "_")
	for start := 0; start <= len(text)-len(tok); {
		idx := strings.Index(text[start:], tok)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(tok)
		leftOK := pos == 0 || !isIdentByte(text[pos-1])
		rightOK := prefix || end == len(text) || !isIdentByte(text[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}
