package expkit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	maxDraftFiles      = 32
	maxDraftTotalBytes = 512 << 10
	maxReadSourceBytes = 256 << 10
)

type DraftFile struct {
	Path       string `json:"path" jsonschema:"Relative POSIX file path inside the rule directory (e.g. main.py or exploit/helper.py; never profile.yaml)"`
	Content    string `json:"content" jsonschema:"Full UTF-8 text content of the file"`
	Executable bool   `json:"executable,omitempty" jsonschema:"Set true if the file needs executable permission (+x)"`
}

// ExpkitDraft 是经 FormAdd 提交与终审入库的不可变规则快照.
type ExpkitDraft struct {
	ID          string      `json:"id" jsonschema:"Rule ID matching profile.yaml id (lowercase alphanumeric hyphen-separated, max 64 chars)"`
	ProfileYAML string      `json:"profile_yaml" jsonschema:"Full UTF-8 content of profile.yaml (version: 2)"`
	Files       []DraftFile `json:"files" jsonschema:"All runtime script/helper files referenced by the rule (excluding profile.yaml)"`
	Notes       string      `json:"notes,omitempty" jsonschema:"Concise engineering notes for the human reviewer summarizing validation/testing performed"`
}

type DraftWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Path    string `json:"path,omitempty"`
}

type ExistingRuleSource struct {
	ID          string      `json:"id"`
	Builtin     bool        `json:"builtin"`
	Image       string      `json:"image"`
	ProfileYAML string      `json:"profile_yaml"`
	Files       []DraftFile `json:"files"`
}

type DraftValidation struct {
	Valid         bool                `json:"valid"`
	Entry         Entry               `json:"entry"`
	Detail        RuleDetail          `json:"detail"`
	ContentSHA256 string              `json:"content_sha256"`
	Existing      *ExistingRuleSource `json:"existing,omitempty"`
	Warnings      []DraftWarning      `json:"warnings,omitempty"`
}

type InstallResult struct {
	Detail        RuleDetail `json:"detail"`
	ContentSHA256 string     `json:"content_sha256"`
	Overrode      bool       `json:"overrode"`
}

var secretProbeSet = sync.OnceValue(func() *rule.ProbeSet {
	return rule.CompileProbeSet(rule.DefaultProbeRules())
})

func cleanDraftPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: invalid file path %q", ErrInvalid, raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: file path %q must be relative", ErrInvalid, raw)
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned != raw {
		return "", fmt.Errorf("%w: file path %q must be a normalized relative path without '.' or '..'", ErrInvalid, raw)
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("%w: hidden or empty path segment in %q is not allowed", ErrInvalid, raw)
		}
	}
	if cleaned == "profile.yaml" {
		return "", fmt.Errorf("%w: profile.yaml must be provided in profile_yaml, not in files", ErrInvalid)
	}
	return cleaned, nil
}

func computeDraftHash(profileYAML string, files []DraftFile) string {
	sorted := slices.Clone(files)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "profile.yaml\x00%d\x00%s\n", len(profileYAML), profileYAML)
	for _, f := range sorted {
		execFlag := "0"
		if f.Executable {
			execFlag = "1"
		}
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%d\x00%s\n", f.Path, execFlag, len(f.Content), f.Content)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *engine) compileDraft(draft ExpkitDraft) (*compiledProfile, []DraftFile, string, error) {
	id := strings.TrimSpace(draft.ID)
	if err := ValidateRuleID(id); err != nil {
		return nil, nil, "", err
	}
	if strings.TrimSpace(draft.ProfileYAML) == "" {
		return nil, nil, "", fmt.Errorf("%w: profile_yaml is required", ErrInvalid)
	}
	if !utf8.ValidString(draft.ProfileYAML) || strings.ContainsRune(draft.ProfileYAML, '\x00') {
		return nil, nil, "", fmt.Errorf("%w: profile_yaml must be valid UTF-8 text without NUL bytes", ErrInvalid)
	}
	if len(draft.Files) == 0 {
		return nil, nil, "", fmt.Errorf("%w: at least one entrypoint file is required in files", ErrInvalid)
	}
	if len(draft.Files) > maxDraftFiles {
		return nil, nil, "", fmt.Errorf("%w: too many files (%d > max %d)", ErrInvalid, len(draft.Files), maxDraftFiles)
	}

	totalBytes := len(draft.ProfileYAML)
	seen := make(map[string]bool, len(draft.Files))
	cleanFiles := make([]DraftFile, 0, len(draft.Files))
	for _, f := range draft.Files {
		rel, err := cleanDraftPath(f.Path)
		if err != nil {
			return nil, nil, "", err
		}
		if seen[rel] {
			return nil, nil, "", fmt.Errorf("%w: duplicate file path %q", ErrInvalid, rel)
		}
		seen[rel] = true
		if !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, '\x00') {
			return nil, nil, "", fmt.Errorf("%w: file %q must be valid UTF-8 text without NUL bytes", ErrInvalid, rel)
		}
		totalBytes += len(f.Content)
		if totalBytes > maxDraftTotalBytes {
			return nil, nil, "", fmt.Errorf("%w: total rule draft size exceeds limit (%d bytes)", ErrInvalid, maxDraftTotalBytes)
		}
		cleanFiles = append(cleanFiles, DraftFile{
			Path:       rel,
			Content:    f.Content,
			Executable: f.Executable,
		})
	}
	sort.Slice(cleanFiles, func(i, j int) bool { return cleanFiles[i].Path < cleanFiles[j].Path })

	cp, err := parseProfile([]byte(draft.ProfileYAML), id, "/draft", s.resolveDefaultImage())
	if err != nil {
		return nil, nil, "", err
	}
	script := cp.profile.Entrypoint[len(cp.profile.Entrypoint)-1]
	relScript := strings.TrimPrefix(script, "/rule/")
	if !seen[relScript] {
		return nil, nil, "", fmt.Errorf("%w: entrypoint script %q is missing from files", ErrInvalid, relScript)
	}
	// 单元素入口自动补齐可执行位.
	if len(cp.profile.Entrypoint) == 1 {
		for i := range cleanFiles {
			if cleanFiles[i].Path == relScript {
				cleanFiles[i].Executable = true
			}
		}
	}

	digest := computeDraftHash(draft.ProfileYAML, cleanFiles)
	return cp, cleanFiles, digest, nil
}

// ReadSource 读取已安装规则的 profile.yaml 与文本源码.
func (s *engine) ReadSource(ctx context.Context, id string) (ExistingRuleSource, error) {
	cp, err := s.lookup(strings.TrimSpace(id))
	if err != nil {
		return ExistingRuleSource{}, err
	}
	root, err := os.OpenRoot(cp.dir)
	if err != nil {
		return ExistingRuleSource{}, fmt.Errorf("open rule directory %s: %w", cp.profile.ID, err)
	}
	defer root.Close()

	profileBytes, err := root.ReadFile("profile.yaml")
	if err != nil {
		return ExistingRuleSource{}, fmt.Errorf("read profile.yaml: %w", err)
	}

	var files []DraftFile
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || ctx.Err() != nil {
			return werr
		}
		if p == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || p == "profile.yaml" {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() || info.Size() > maxReadSourceBytes {
			return nil
		}
		raw, rerr := root.ReadFile(p)
		if rerr != nil || !utf8.Valid(raw) || strings.ContainsRune(string(raw), '\x00') {
			return nil
		}
		files = append(files, DraftFile{
			Path:       p,
			Content:    string(raw),
			Executable: info.Mode().Perm()&0o111 != 0,
		})
		return nil
	})
	if err != nil {
		return ExistingRuleSource{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	return ExistingRuleSource{
		ID:          cp.profile.ID,
		Builtin:     cp.builtin,
		Image:       s.effectiveImage(cp),
		ProfileYAML: string(profileBytes),
		Files:       files,
	}, nil
}

// ValidateDraft 对草稿执行 Schema, 指纹 DSL, 入口脚本与密钥特征静态检查.
func (s *engine) ValidateDraft(ctx context.Context, draft ExpkitDraft) (DraftValidation, error) {
	cp, cleanFiles, digest, err := s.compileDraft(draft)
	if err != nil {
		return DraftValidation{}, err
	}
	img := s.effectiveImage(cp)
	ready := false
	if s.runner != nil {
		ready, _ = s.runner.HasImage(ctx, img)
	}

	var warnings []DraftWarning
	var existing *ExistingRuleSource
	if src, serr := s.ReadSource(ctx, cp.profile.ID); serr == nil {
		existing = &src
		if src.Builtin {
			warnings = append(warnings, DraftWarning{
				Code:    "override_builtin",
				Message: fmt.Sprintf("Rule ID %q matches a built-in rule; installing will override it in runtime/expkit/rules", cp.profile.ID),
			})
		} else {
			warnings = append(warnings, DraftWarning{
				Code:    "override_user",
				Message: fmt.Sprintf("Rule ID %q already exists in runtime/expkit/rules; installing will replace it", cp.profile.ID),
			})
		}
	}
	if cp.customImage {
		warnings = append(warnings, DraftWarning{
			Code:    "custom_image",
			Message: fmt.Sprintf("Rule declares a custom container image (%s) instead of inheriting the Ocellus sandbox image", cp.profile.Image),
			Path:    "profile.yaml",
		})
	}
	if len(cp.profile.Ports) > 0 {
		warnings = append(warnings, DraftWarning{
			Code:    "host_ports",
			Message: fmt.Sprintf("Rule declares %d OOB port mapping(s) bound on the host during execution", len(cp.profile.Ports)),
			Path:    "profile.yaml",
		})
	}
	if cp.profile.Target.Literal != "" {
		warnings = append(warnings, DraftWarning{
			Code:    "target_literal",
			Message: fmt.Sprintf("Rule hardcodes target.literal (%s), limiting reuse across targets", cp.profile.Target.Literal),
			Path:    "profile.yaml",
		})
	}

	ps := secretProbeSet()
	scanSecrets := func(relPath, content string) {
		hits := ps.ExtractSecrets(relPath, "expkit_draft", content)
		if len(hits) > 0 {
			warnings = append(warnings, DraftWarning{
				Code:    "possible_secret",
				Message: fmt.Sprintf("Detected %d possible hardcoded secret/credential pattern(s) in %s", len(hits), relPath),
				Path:    relPath,
			})
		}
	}
	scanSecrets("profile.yaml", draft.ProfileYAML)
	for _, f := range cleanFiles {
		scanSecrets(f.Path, f.Content)
	}

	return DraftValidation{
		Valid:         true,
		Entry:         cp.toEntry(img, ready),
		Detail:        cp.toDetail(img, ready),
		ContentSHA256: digest,
		Existing:      existing,
		Warnings:      warnings,
	}, nil
}

func (s *engine) dryRun(ctx context.Context, draft ExpkitDraft, req RunRequest, rt route, onOutput func(tail string)) (RunResult, error) {
	if s.runner == nil {
		return RunResult{}, ErrNoRunner
	}
	cp, cleanFiles, _, err := s.compileDraft(draft)
	if err != nil {
		return RunResult{}, err
	}
	if err := os.MkdirAll(s.tempPath, 0o700); err != nil {
		return RunResult{}, fmt.Errorf("prepare draft temp dir: %w", err)
	}
	tag := strings.ToLower(rand.Text())
	stageDir := filepath.Join(s.tempPath, "draft-"+tag[:min(12, len(tag))])
	if err := stageRuleFiles(stageDir, draft.ProfileYAML, cleanFiles, true); err != nil {
		_ = os.RemoveAll(stageDir)
		return RunResult{}, err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	cp.dir = stageDir
	req.RuleID = cp.profile.ID
	return s.runCompiled(ctx, cp, req, rt, onOutput)
}

// installDraft 校验草稿并通过暂存, 备份与重命名原子写入规则目录.
func (s *engine) installDraft(ctx context.Context, draft ExpkitDraft, allowOverride bool) (InstallResult, error) {
	s.installMu.Lock()
	defer s.installMu.Unlock()

	val, err := s.ValidateDraft(ctx, draft)
	if err != nil {
		return InstallResult{}, err
	}
	_, cleanFiles, digest, err := s.compileDraft(draft)
	if err != nil {
		return InstallResult{}, err
	}
	if val.Existing != nil && !allowOverride {
		return InstallResult{}, fmt.Errorf("%w: rule %q already exists (set allow_override=true to replace or rename the rule id)", ErrConflict, draft.ID)
	}

	if err := os.MkdirAll(s.rulesPath, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("prepare rules directory: %w", err)
	}
	if err := os.MkdirAll(s.tempPath, 0o700); err != nil {
		return InstallResult{}, fmt.Errorf("prepare staging directory: %w", err)
	}

	tag := strings.ToLower(rand.Text())
	stageDir := filepath.Join(s.tempPath, ".install-"+draft.ID+"-"+tag[:min(10, len(tag))])
	if err := stageRuleFiles(stageDir, draft.ProfileYAML, cleanFiles, false); err != nil {
		_ = os.RemoveAll(stageDir)
		return InstallResult{}, err
	}

	targetDir := filepath.Join(s.rulesPath, draft.ID)
	var backupDir string
	if _, statErr := os.Stat(targetDir); statErr == nil {
		backupDir = filepath.Join(s.tempPath, ".backup-"+draft.ID+"-"+tag[:min(10, len(tag))])
		if err := os.Rename(targetDir, backupDir); err != nil {
			_ = os.RemoveAll(stageDir)
			return InstallResult{}, fmt.Errorf("backup existing rule directory: %w", err)
		}
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		_ = os.RemoveAll(stageDir)
		return InstallResult{}, statErr
	}

	if err := os.Rename(stageDir, targetDir); err != nil {
		_ = os.RemoveAll(stageDir)
		if backupDir != "" {
			_ = os.Rename(backupDir, targetDir)
		}
		return InstallResult{}, fmt.Errorf("install rule %q: %w", draft.ID, err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	detail, err := s.Get(ctx, draft.ID)
	if err != nil {
		return InstallResult{}, err
	}
	return InstallResult{
		Detail:        detail,
		ContentSHA256: digest,
		Overrode:      val.Existing != nil,
	}, nil
}

// deleteRule 删除用户规则; restored 表示同名内置规则恢复生效.
func (s *engine) deleteRule(id string) (restored bool, err error) {
	if err := ValidateRuleID(id); err != nil {
		return false, err
	}
	s.installMu.Lock()
	defer s.installMu.Unlock()

	userDirs, _, err := scanRuleDir(s.rulesPath)
	if err != nil {
		return false, err
	}
	bundledDirs, _, err := scanRuleDir(s.bundledPath)
	if err != nil {
		return false, err
	}
	builtin := slices.Contains(bundledDirs, id)
	if !slices.Contains(userDirs, id) {
		if builtin {
			return false, fmt.Errorf("%w: rule %q is built in and cannot be deleted", ErrInvalid, id)
		}
		return false, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err := os.MkdirAll(s.tempPath, 0o700); err != nil {
		return false, fmt.Errorf("prepare staging directory: %w", err)
	}
	tag := strings.ToLower(rand.Text())
	trash := filepath.Join(s.tempPath, ".delete-"+id+"-"+tag[:min(10, len(tag))])
	if err := os.Rename(filepath.Join(s.rulesPath, id), trash); err != nil {
		return false, fmt.Errorf("delete rule %q: %w", id, err)
	}
	_ = os.RemoveAll(trash)
	return builtin, nil
}

func stageRuleFiles(dir, profileYAML string, files []DraftFile, readOnly bool) error {
	dirMode := os.FileMode(0o755)
	fileMode := os.FileMode(0o644)
	execMode := os.FileMode(0o755)
	if readOnly {
		dirMode = 0o700
		fileMode = 0o400
		execMode = 0o500
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.yaml"), []byte(profileYAML), fileMode); err != nil {
		return fmt.Errorf("write profile.yaml: %w", err)
	}
	for _, f := range files {
		dst := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), dirMode); err != nil {
			return fmt.Errorf("create subdir for %s: %w", f.Path, err)
		}
		mode := fileMode
		if f.Executable {
			mode = execMode
		}
		if err := os.WriteFile(dst, []byte(f.Content), mode); err != nil {
			return fmt.Errorf("write %s: %w", f.Path, err)
		}
	}
	return nil
}
