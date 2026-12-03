// Package skill 实现按需加载的操作手册 (目录内含 SKILL.md 与可选参考文件).
package skill

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/clip"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"

	"go.yaml.in/yaml/v4"

	"github.com/ccobcode/ocellus/runtime/internal/agent/frontmatter"
)

const (
	maxNameLen        = 64
	maxDescriptionLen = 1024
	// maxListingLen 限制清单条目 (description + when_to_use) 的最大字符数.
	maxListingLen = 1536
)

var nameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Skill 为无状态操作手册定义, 可被多个会话并发复用.
type Skill struct {
	// Name 为完整名; 插件 Skill 带 <plugin>: 前缀.
	Name        string
	Description string
	WhenToUse   string
	Body        string
	// Scope 为作用域 (ScopePlugin, ScopeGlobal, ScopeProject); 插件 Skill 需由 Role 显式引用, 全局与项目级对所有 Role 可见.
	Scope string
	// Dir 为宿主机绝对目录路径 (来源经 At 绑定位置时填充).
	Dir string

	dir fs.FS
}

const ProjectDir = layout.Skills

const (
	ScopePlugin  = "plugin"
	ScopeGlobal  = "global"
	ScopeProject = "project"
)

// At 为 fsys 绑定宿主机根路径 dir, 使加载的 Skill 填充 Skill.Dir.
func At(fsys fs.FS, dir string) fs.FS {
	if fsys == nil {
		return nil
	}
	return located{FS: fsys, dir: dir}
}

type located struct {
	fs.FS
	dir string
}

// Load 加载 fsys 下全部 skills/<name>/SKILL.md; 为空或任一项不合规即返回错误.
func Load(fsys fs.FS, prefix, scope string) ([]Skill, error) {
	skills, errs := Scan(fsys, prefix, scope)
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if len(skills) == 0 {
		return nil, errors.New("no skills/<name>/SKILL.md found")
	}
	return skills, nil
}

// Scan 扫描 fsys 下的 Skill, 跳过不合规项并逐条收集错误.
func Scan(fsys fs.FS, prefix, scope string) ([]Skill, []error) {
	paths, err := fs.Glob(fsys, "skills/*/SKILL.md")
	if err != nil {
		return nil, []error{err}
	}
	var out []Skill
	var errs []error
	for _, p := range paths {
		s, err := load(fsys, p)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		s.Name, s.Scope = prefix+s.Name, scope
		if l, ok := fsys.(located); ok && l.dir != "" {
			s.Dir = filepath.Join(l.dir, filepath.FromSlash(path.Dir(p)))
		}
		out = append(out, s)
	}
	return out, errs
}

func load(fsys fs.FS, file string) (Skill, error) {
	raw, err := fs.ReadFile(fsys, file)
	if err != nil {
		return Skill{}, err
	}
	s, err := parse(string(raw))
	if err != nil {
		return Skill{}, err
	}
	dir := path.Dir(file)
	if s.Name != path.Base(dir) {
		return Skill{}, fmt.Errorf("name %q must match its directory name", s.Name)
	}
	if s.dir, err = fs.Sub(fsys, dir); err != nil {
		return Skill{}, err
	}
	return s, nil
}

func (s Skill) Listing() string {
	return clip.Runes(strings.TrimSpace(s.Description+" "+s.WhenToUse), maxListingLen)
}

var ErrDeclaresRoles = errors.New("frontmatter does not declare roles: roles reference a plugin's skills in their skills list, and every role can use an external skill")

// parse 解析 SKILL.md; 仅读取 name, description 与 when_to_use, 禁止声明 roles (依赖方向固定为 Role 引用 Skill).
func parse(raw string) (Skill, error) {
	var meta struct {
		Name        string    `yaml:"name"`
		Description string    `yaml:"description"`
		WhenToUse   string    `yaml:"when_to_use"`
		Roles       yaml.Node `yaml:"roles"` // 存在即报错 (含空值)
	}
	body, err := frontmatter.Parse(raw, &meta)
	if err != nil {
		return Skill{}, err
	}
	if !meta.Roles.IsZero() {
		return Skill{}, ErrDeclaresRoles
	}
	if len(meta.Name) > maxNameLen || !nameRE.MatchString(meta.Name) {
		return Skill{}, fmt.Errorf("invalid name %q: at most %d characters, lowercase letters, digits and single hyphens", meta.Name, maxNameLen)
	}
	description := strings.Join(strings.Fields(meta.Description), " ")
	if n := utf8.RuneCountInString(description); n == 0 || n > maxDescriptionLen {
		return Skill{}, fmt.Errorf("description must have 1 to %d characters, got %d", maxDescriptionLen, n)
	}
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if body == "" {
		return Skill{}, errors.New("the body is empty")
	}
	return Skill{Name: meta.Name, Description: description, WhenToUse: strings.Join(strings.Fields(meta.WhenToUse), " "), Body: body}, nil
}

// Check 按运行时同一规则校验 SKILL.md 是否匹配目录 dir, 供控制台保存前调用.
func Check(dir, raw string) error {
	s, err := parse(raw)
	if err != nil {
		return err
	}
	if s.Name != dir {
		return fmt.Errorf("name %q must match its directory name (%s)", s.Name, dir)
	}
	return nil
}

func ValidName(name string) bool { return len(name) <= maxNameLen && nameRE.MatchString(name) }

const maxFiles = 200

// Files 返回 Skill 目录内按路径排序的普通文件 (含 SKILL.md), 至多 maxFiles 个.
func (s Skill) Files() ([]string, error) {
	if s.dir == nil {
		return []string{}, nil
	}
	out := []string{}
	err := fs.WalkDir(s.dir, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if len(out) == maxFiles {
				return fs.SkipAll
			}
			out = append(out, p)
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

func (s Skill) ReadFile(rel string) (string, error) {
	b, err := fs.ReadFile(s.dir, rel) // fs.FS 限制路径不出 Skill 目录
	if err != nil {
		return "", fmt.Errorf("read %s: %w", rel, err)
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("%s is not a text file", rel)
	}
	return string(b), nil
}
