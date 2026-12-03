package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
)

// 将团队模板携带的 Skill 按 (automator_id, template) 增量补种至工作空间项目 Skill 目录, 记于 skills-seeded, 保留已有同名目录.

const skillsSeeded = layout.SkillsSeeded
const seedTimeout = 30 * time.Second

type seedRecord struct {
	Templates map[string]string `json:"templates"`
	SeededAt  time.Time         `json:"seeded_at"`
}

func seedKey(automatorID, template string) string {
	return automatorID + "/" + template
}

func (m *Module) seedTeamSkillsLogged(ctx context.Context, workspaceID int64, automatorID, template string) {
	if err := m.seedTeamSkills(ctx, workspaceID, automatorID, template); err != nil {
		slog.Warn("seed team template skills into the workspace", "workspace", workspaceID, "automator", automatorID, "template", template, "err", err)
	}
}

func (m *Module) seedTeamSkills(ctx context.Context, workspaceID int64, automatorID, template string) error {
	if template == "" {
		return nil
	}
	return m.seedPairs(ctx, workspaceID, [][2]string{{automatorID, template}})
}

func (m *Module) seedPairs(ctx context.Context, workspaceID int64, pairs [][2]string) error {
	if len(pairs) == 0 {
		return nil
	}
	m.seedMu.Lock()
	defer m.seedMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, seedTimeout)
	defer cancel()
	root, err := os.OpenRoot(m.Workspaces.OcellusDir(workspaceID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	rec := seedRecord{Templates: map[string]string{}}
	if raw, err := root.ReadFile(skillsSeeded); err == nil {
		_ = json.Unmarshal(raw, &rec)
		if rec.Templates == nil {
			rec.Templates = map[string]string{}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var added []string
	var names []string
	for _, pair := range pairs {
		automatorID, template := pair[0], pair[1]
		k := seedKey(automatorID, template)
		if _, done := rec.Templates[k]; done {
			continue
		}
		if rec.Templates[automatorID] == template {
			continue
		}
		ts, err := m.Engine.TeamSkills(ctx, automatorID, template)
		if err != nil {
			return err
		}
		copied, err := copySkills(root, ts.Dir)
		names = append(names, copied...)
		if err != nil {
			return err
		}
		rec.Templates[k] = template
		added = append(added, k)
	}
	if len(added) == 0 {
		return nil
	}
	rec.SeededAt = time.Now().UTC()
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(path.Dir(skillsSeeded), 0o755); err != nil {
		return err
	}
	if err := writeSeedFile(root, skillsSeeded, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	slices.Sort(added)
	slog.Info("team template skills seeded", "workspace", workspaceID, "templates", strings.Join(added, ", "), "skills", strings.Join(names, ", "))
	return nil
}

func copySkills(root *os.Root, src string) ([]string, error) {
	if src == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !skill.ValidName(name) {
			continue
		}
		if st, err := os.Lstat(filepath.Join(src, name, "SKILL.md")); err != nil || !st.Mode().IsRegular() {
			continue
		}
		dst := path.Join(skill.ProjectDir, name)
		if _, err := root.Lstat(dst); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return names, err
		}
		if err := copyTree(root, filepath.Join(src, name), dst); err != nil {
			_ = root.RemoveAll(dst)
			return names, fmt.Errorf("copy the template's skill %s: %w", name, err)
		}
		names = append(names, name)
	}
	return names, nil
}

func copyTree(root *os.Root, src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := path.Join(dst, filepath.ToSlash(rel))
		if d.IsDir() {
			return root.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return createFile(root, target, data, info.Mode().Perm()|0o600)
	})
}

func createFile(root *os.Root, name string, data []byte, perm fs.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func writeSeedFile(root *os.Root, name string, data []byte, perm fs.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
