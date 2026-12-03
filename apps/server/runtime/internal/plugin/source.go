package plugin

import (
	"context"
	"slices"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// Source 将插件集合适配为 contrib.Source; 设置 drop 时启动装配失败会逐个剔除故障插件.
type Source struct {
	plugins []Plugin
	refresh func(ctx context.Context, plugin string) error
	drop    func(id string, err error)
	catalog *Catalog
}

func NewSource(plugins []Plugin, refresh func(ctx context.Context, plugin string) error) *Source {
	return &Source{plugins: plugins, refresh: refresh}
}

func (s *Source) Assemble(svc contrib.Services, tools *contrib.ToolRegistry) (contrib.Catalog, []contrib.Automator, error) {
	opts := Options{Host: svc.Host, ExternalSkills: svc.ExternalSkills, ProjectSkills: svc.ProjectSkills, Refresh: s.refresh}
	base := tools.Snapshot()
	cat, automators, err := AssembleWith(opts, tools, s.plugins...)
	if err != nil && s.drop != nil {
		var kept []Plugin
		for _, p := range s.plugins {
			if err := tools.Replace(base); err != nil {
				return nil, nil, err
			}
			if _, _, err := AssembleWith(opts, tools, append(slices.Clone(kept), p)...); err != nil {
				s.drop(p.ID(), err)
				continue
			}
			kept = append(kept, p)
		}
		if err := tools.Replace(base); err != nil {
			return nil, nil, err
		}
		s.plugins = kept
		cat, automators, err = AssembleWith(opts, tools, kept...)
	}
	if err != nil {
		return nil, nil, err
	}
	s.catalog = cat
	return cat, automators, nil
}

func (s *Source) Catalog() *Catalog { return s.catalog }
