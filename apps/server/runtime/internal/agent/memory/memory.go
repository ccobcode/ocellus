// Package memory 管理工作空间与全局两级文件记忆, 统一 Harness 与设置接口的路径及契约 (contract.md).
package memory

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/frontmatter"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"go.yaml.in/yaml/v4"
)

// Dir 为运行时目录下的全局记忆目录名; 工作空间记忆位于 layout.Memory.
const Dir = "memory"

const Index = layout.MemoryIndex
const MaxIndexLines = 200
const MaxIndexBytes = 25 * 1024

const (
	ContextLead = "Codebase and user instructions are shown below. Be sure to adhere to these instructions. IMPORTANT: These instructions OVERRIDE any default behavior and you MUST follow them exactly as written.\n"
	autoMemory  = " (user's auto-memory, persists across conversations)"
)

//go:embed contract.md
var Contract string

var ErrInvalid = errors.New("invalid memory file")
var ErrConflict = errors.New("memory file changed; reload before saving")

type Store struct {
	// GlobalEnabled 报告指定工作空间是否启用全局记忆 (nil 时默认启用).
	GlobalEnabled func(workspaceID int64) bool
	Home          string
	OcellusDir    func(workspaceID int64) string
	// OcellusPath 将工作空间相对路径映射为会话侧绝对路径 (供上下文提示使用, nil 时回退宿主机路径).
	OcellusPath     func(workspaceID int64, rel string) string
	EnsureWorkspace func(int64) error
	mu              sync.Mutex
}

type File struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Content     string `json:"content"`
	Revision    string `json:"revision"`
	Error       string `json:"error,omitempty"`
}

type Listing struct {
	Directory string `json:"directory"`
	Files     []File `json:"files"`
}

func (s *Store) location(workspaceID int64) (base, rel string) {
	if workspaceID == 0 {
		return s.Home, Dir
	}
	if s.OcellusDir == nil {
		return "", layout.Memory
	}
	return s.OcellusDir(workspaceID), layout.Memory
}

func (s *Store) Directory(workspaceID int64) string {
	base, rel := s.location(workspaceID)
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	return filepath.Join(base, filepath.FromSlash(rel))
}

func validName(name string) bool {
	return name != "" && name == path.Base(name) && !strings.ContainsAny(name, "\\\r\n") && strings.HasSuffix(name, ".md") && !strings.HasPrefix(name, ".")
}

func (s *Store) root(workspaceID int64, create bool) (*fsx.Root, string, error) {
	if workspaceID < 0 || (workspaceID > 0 && s.OcellusDir == nil) {
		return nil, "", ErrInvalid
	}
	if create && workspaceID > 0 && s.EnsureWorkspace != nil {
		if err := s.EnsureWorkspace(workspaceID); err != nil {
			return nil, "", err
		}
	}
	base, rel := s.location(workspaceID)
	root, err := fsx.New(base)
	return root, rel, err
}

func describe(name, content string) File {
	f := File{Path: name, Name: name, Content: content, Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
	if name == Index {
		if _, truncated := Prefix(content); truncated {
			f.Error = "Only the first 200 lines or 25 KB of MEMORY.md are loaded."
		}
		return f
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		Type        string `yaml:"type"`
	}
	if _, err := frontmatter.Parse(content, &meta); err != nil {
		f.Error = err.Error()
		if errors.Is(err, frontmatter.ErrMissing) || errors.Is(err, frontmatter.ErrUnclosed) {
			f.Error = "Topic files need name, description and type in YAML frontmatter."
		}
		return f
	}
	f.Name, f.Description, f.Type = meta.Name, meta.Description, meta.Type
	if strings.TrimSpace(meta.Name) == "" || strings.TrimSpace(meta.Description) == "" {
		f.Error = "Memory name and description are required."
	}
	switch meta.Type {
	case "user", "feedback", "project", "reference":
	default:
		f.Error = "Memory type must be user, feedback, project or reference."
	}
	return f
}

// stamp 在主题文件的 YAML frontmatter 中写入或更新 UTC 时间戳 modified; 非映射 frontmatter 原样返回.
func stamp(content string) string {
	var document yaml.Node
	body, err := frontmatter.Parse(strings.ReplaceAll(content, "\r\n", "\n"), &document)
	if err != nil || len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return content
	}
	mapping := document.Content[0]
	value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: time.Now().UTC().Format(time.RFC3339)}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "modified" {
			mapping.Content[i+1] = value
			raw, err := yaml.Marshal(&document)
			if err != nil {
				return content
			}
			return "---\n" + string(raw) + "---\n" + body
		}
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "modified"}, value)
	raw, err := yaml.Marshal(&document)
	if err != nil {
		return content
	}
	return "---\n" + string(raw) + "---\n" + body
}

func Prefix(text string) (string, bool) {
	end := len(text)
	lines := 0
	for i, c := range text {
		if c == '\n' {
			lines++
			if lines == MaxIndexLines {
				end = i + 1
				break
			}
		}
	}
	if end > MaxIndexBytes {
		end = MaxIndexBytes
		for end > 0 && !utf8.ValidString(text[:end]) {
			end--
		}
	}
	return text[:end], end < len(text)
}

func (s *Store) List(workspaceID int64) (Listing, error) {
	out := Listing{Directory: s.Directory(workspaceID), Files: []File{}}
	root, rel, err := s.root(workspaceID, false)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	entries, err := root.List(rel)
	if fsx.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	for _, entry := range entries {
		if entry.Kind != "file" || !validName(entry.Name) {
			continue
		}
		content, _, err := root.ReadAll(path.Join(rel, entry.Name))
		if err != nil {
			out.Files = append(out.Files, File{Path: entry.Name, Name: entry.Name, Error: err.Error()})
			continue
		}
		out.Files = append(out.Files, describe(entry.Name, content))
	}
	return out, nil
}

// Save 基于 revision (内容 SHA-256, 空串表示新建) 实施乐观锁写入; 主题文件校验 frontmatter 并更新 modified, MEMORY.md 原样写入.
func (s *Store) Save(workspaceID int64, name, content, revision string) (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validName(name) || len(content) > fsx.MaxPreview {
		return File{}, ErrInvalid
	}
	f := describe(name, content)
	if name != Index && f.Error != "" {
		return File{}, fmt.Errorf("%w: %s", ErrInvalid, f.Error)
	}
	if name != Index {
		content = stamp(content)
	}
	root, rel, err := s.root(workspaceID, true)
	if err != nil {
		return File{}, err
	}
	err = root.Rewrite(path.Join(rel, name), revision == "", func(old []byte, exists bool) ([]byte, error) {
		if exists && describe(name, string(old)).Revision != revision || !exists && revision != "" {
			return nil, ErrConflict
		}
		return []byte(content), nil
	})
	if revision != "" && fsx.IsNotExist(err) {
		err = ErrConflict
	}
	return describe(name, content), err
}

func (s *Store) Delete(workspaceID int64, name, revision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validName(name) {
		return ErrInvalid
	}
	root, rel, err := s.root(workspaceID, false)
	if err != nil {
		return err
	}
	content, _, err := root.ReadAll(path.Join(rel, name))
	if err != nil {
		return err
	}
	if describe(name, content).Revision != revision {
		return ErrConflict
	}
	return root.Delete(path.Join(rel, name))
}

func (s *Store) Scopes(workspaceID int64) []int64 {
	scopes := []int64{}
	if s.GlobalEnabled == nil || s.GlobalEnabled(workspaceID) {
		scopes = append(scopes, 0)
	}
	if workspaceID > 0 && (len(scopes) == 0 || filepath.Clean(s.Directory(workspaceID)) != filepath.Clean(s.Directory(0))) {
		scopes = append(scopes, workspaceID)
	}
	return scopes
}

func (s *Store) contextDirectory(scopeID int64) string {
	if scopeID == 0 || s.OcellusPath == nil {
		return s.Directory(scopeID)
	}
	return s.OcellusPath(scopeID, layout.Memory)
}

func (s *Store) Instructions() string { return Contract }

// Directories 返回会话可用的记忆目录列表; 与全局记忆目录重叠时标注工作空间记忆不可用.
func (s *Store) Directories(workspaceID int64) string {
	var lines []string
	for _, id := range s.Scopes(workspaceID) {
		if err := s.CheckAccess(workspaceID, s.Directory(id), false); err != nil {
			lines = append(lines, "Workspace memory is unavailable because its directory overlaps global memory.")
			continue
		}
		scope := "Workspace"
		if id == 0 {
			scope = "Global"
		}
		lines = append(lines, fmt.Sprintf("%s memory directory: %s", scope, s.contextDirectory(id)))
	}
	return strings.Join(lines, "\n")
}

func (s *Store) Context(workspaceID int64) (string, []int64) {
	scopes := s.Scopes(workspaceID)
	var b strings.Builder
	b.WriteString(ContextLead)
	for _, id := range scopes {
		if err := s.CheckAccess(workspaceID, s.Directory(id), false); err != nil {
			b.WriteString("\nWorkspace memory is unavailable because its directory overlaps global memory.\n")
			continue
		}
		fmt.Fprintf(&b, "\nContents of %s%s:\n\n", path.Join(s.contextDirectory(id), Index), autoMemory)
		root, rel, err := s.root(id, false)
		if errors.Is(err, fs.ErrNotExist) {
			b.WriteString("(empty)\n")
			continue
		}
		if err != nil {
			fmt.Fprintf(&b, "(unavailable: %v)\n", err)
			continue
		}
		raw, more, err := root.ReadRange(path.Join(rel, Index), 0, MaxIndexBytes+4)
		if fsx.IsNotExist(err) {
			b.WriteString("(empty)\n")
			continue
		}
		if err != nil {
			fmt.Fprintf(&b, "(unavailable: %v)\n", err)
			continue
		}
		prefix, clipped := Prefix(string(raw))
		fmt.Fprintf(&b, "%s\n", prefix)
		if clipped || more {
			b.WriteString("\n> WARNING: MEMORY.md is truncated at 200 lines or 25 KB. Shorten it and keep detail in topic files.\n")
		}
	}
	return strings.TrimSuffix(b.String(), "\n"), scopes
}

// AfterWrite 在文件工具写入宿主机路径 filename 后更新记忆主题文件的 modified, 或对超限/近限的 MEMORY.md 返回提示.
func (s *Store) AfterWrite(workspaceID int64, filename string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	filename = filepath.Clean(filename)
	if real, err := filepath.EvalSymlinks(filename); err == nil {
		filename = real
	}
	for _, id := range s.Scopes(workspaceID) {
		dir := s.Directory(id)
		rel, err := filepath.Rel(dir, filename)
		if err != nil || !validName(rel) {
			continue
		}
		root, base, err := s.root(id, false)
		if err != nil {
			return "", err
		}
		if rel == Index {
			content, _, err := root.ReadAll(path.Join(base, rel))
			if err != nil {
				return "", err
			}
			prefix, clipped := Prefix(content)
			if clipped {
				return "MEMORY.md was saved but exceeds the 200-line or 25 KB context limit. Shorten the index; keep details in topic files.", nil
			}
			if len(prefix) > MaxIndexBytes*9/10 || strings.Count(prefix, "\n") >= 180 {
				return "MEMORY.md is nearing its context limit. Keep one short link per memory and move details into topic files.", nil
			}
			return "", nil
		}
		err = root.Rewrite(path.Join(base, rel), false, func(old []byte, _ bool) ([]byte, error) { return []byte(stamp(string(old))), nil })
		return "", err
	}
	return "", nil
}

// CheckAccess 在禁用全局记忆的工作空间 (如沙箱模式) 中阻断对全局记忆目录的直接及递归访问.
func (s *Store) CheckAccess(workspaceID int64, filename string, recursive bool) error {
	if s.GlobalEnabled == nil || s.GlobalEnabled(workspaceID) {
		return nil
	}
	if real, err := filepath.EvalSymlinks(filename); err == nil {
		filename = real
	}
	global := s.Directory(0)
	if real, err := filepath.EvalSymlinks(global); err == nil {
		global = real
	}
	if within(global, filename) || recursive && within(filename, global) {
		return fmt.Errorf("sandbox sessions use workspace memory only")
	}
	return nil
}

func within(base, filename string) bool {
	rel, err := filepath.Rel(base, filename)
	if err == nil && filepath.IsLocal(rel) {
		return true
	}
	// 通过 os.SameFile 兜底识别大小写不敏感文件系统与目录别名.
	root, err := os.Stat(base)
	if err != nil {
		return false
	}
	for current := filename; ; current = filepath.Dir(current) {
		info, err := os.Stat(current)
		if err == nil && os.SameFile(root, info) {
			return true
		}
		if filepath.Dir(current) == current {
			return false
		}
	}
}
