package skill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

const File = "SKILL.md"

var (
	ErrBadName     = errors.New("a name is lowercase letters, digits and single hyphens, at most 64 characters")
	ErrExists      = errors.New("a skill with this name already exists")
	ErrNotExternal = errors.New("not an external skill")
	ErrInvalid     = errors.New("SKILL.md is invalid; it was not saved")
	ErrBadPath     = errors.New("the path must be inside this skill's directory")
	ErrMainFile    = errors.New("SKILL.md cannot be deleted on its own; delete the whole skill")
)

// External 管理全局外部 Skill 目录 (经 fsx 限定在 Dir 内), 写 SKILL.md 前经 Check 校验.
type External struct {
	Dir string
}

type Broken struct {
	Name    string
	Problem string
}

func (x External) root(create bool) (*fsx.Root, error) {
	if create {
		if err := os.MkdirAll(x.Dir, 0o755); err != nil {
			return nil, err
		}
	}
	return fsx.New(x.Dir)
}

func (x External) Has(name string) bool {
	_, err := x.existing(name)
	return err == nil
}

func (x External) existing(name string) (*fsx.Root, error) {
	if !ValidName(name) {
		return nil, ErrNotExternal
	}
	root, err := x.root(false)
	if err != nil {
		return nil, ErrNotExternal
	}
	if _, err := root.List(name); err != nil {
		return nil, ErrNotExternal
	}
	return root, nil
}

// Broken 列出目录中未进入 seen 清单且校验失败的外部 Skill.
func (x External) Broken(seen map[string]bool) []Broken {
	root, err := x.root(false)
	if err != nil {
		return nil
	}
	entries, err := root.List("")
	if err != nil {
		return nil
	}
	var out []Broken
	for _, e := range entries {
		if e.Kind != "dir" || seen[e.Name] {
			continue
		}
		problem := fmt.Sprintf("directory name %q cannot be a skill name: use lowercase letters, digits and single hyphens", e.Name)
		if ValidName(e.Name) {
			raw, _, err := root.ReadAll(path.Join(e.Name, File))
			switch {
			case fsx.IsNotExist(err):
				problem = "SKILL.md is missing"
			case err != nil:
				problem = err.Error()
			default:
				if err := Check(e.Name, raw); err != nil {
					problem = err.Error()
				} else {
					continue // 已修复合规, 留待下次清单加载
				}
			}
		}
		out = append(out, Broken{Name: e.Name, Problem: problem})
	}
	return out
}

func (x External) Create(name, description string) error {
	if !ValidName(name) {
		return ErrBadName
	}
	if x.Has(name) {
		return ErrExists
	}
	desc := strings.Join(strings.Fields(description), " ")
	raw := fmt.Sprintf("---\nname: %s\ndescription: %q\n---\n\n# %s\n", name, desc, name)
	if err := Check(name, raw); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	root, err := x.root(true)
	if err != nil {
		return err
	}
	return root.Write(path.Join(name, File), raw)
}

func (x External) Delete(name string) error {
	root, err := x.existing(name)
	if err != nil {
		return err
	}
	return root.Delete(name)
}

// Files 列出外部 Skill 目录内按路径排序的文件, 最多遍历 4 层且上限 fsx.MaxList 个.
func (x External) Files(name string) ([]string, error) {
	root, err := x.existing(name)
	if err != nil {
		return nil, err
	}
	files := []string{}
	if err := walkFiles(root, name, "", 0, &files); err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

func walkFiles(root *fsx.Root, base, rel string, depth int, out *[]string) error {
	entries, err := root.List(path.Join(base, rel))
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := path.Join(rel, e.Name)
		switch {
		case len(*out) >= fsx.MaxList:
			return nil
		case e.Kind == "dir" && depth < 4:
			if err := walkFiles(root, base, p, depth+1, out); err != nil {
				return err
			}
		case e.Kind == "file":
			*out = append(*out, p)
		}
	}
	return nil
}

func (x External) Read(name, rel string) (string, error) {
	root, err := x.existing(name)
	if err != nil {
		return "", err
	}
	text, _, err := root.ReadAll(path.Join(name, rel))
	return text, err
}

// Write 覆写外部 Skill 内的文本文件 (上限 fsx.MaxPreview); 写 SKILL.md 前经 Check 校验.
func (x External) Write(name, rel, content string) error {
	root, err := x.existing(name)
	if err != nil {
		return err
	}
	if len(content) > fsx.MaxPreview {
		return fmt.Errorf("%w: over 1 MB", fsx.ErrTooLarge)
	}
	if rel == File {
		if err := Check(name, content); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	return root.Write(path.Join(name, rel), content)
}

// DeleteFile 删除外部 Skill 内的单个文件; 禁止单独删除 SKILL.md.
func (x External) DeleteFile(name, rel string) error {
	root, err := x.existing(name)
	if err != nil {
		return err
	}
	if rel == File || rel == "." {
		return ErrMainFile
	}
	return root.Delete(path.Join(name, rel))
}

// CleanPath 规整 Skill 内相对路径 (空串默认 SKILL.md), 越界路径返回 ErrBadPath.
func CleanPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return File, nil
	}
	clean := path.Clean(p)
	if !fs.ValidPath(clean) {
		return "", ErrBadPath
	}
	return clean, nil
}
