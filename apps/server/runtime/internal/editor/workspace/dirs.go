package workspace

import "slices"

// ExternalDirs 记录用户自选工作目录映射 (workspaceID -> 规范化绝对路径列表); 删除工作空间与启动矫正时保留用户目录.
type ExternalDirs struct{ byWorkspace[[]string] }

func (d *ExternalDirs) SetWorkspace(id int64, dir string, extra ...string) {
	d.set(id, append([]string{dir}, extra...))
}

func (d *ExternalDirs) Get(id int64) (dir string, ok bool) {
	if paths, _ := d.get(id); len(paths) > 0 {
		return paths[0], true
	}
	return "", false
}

func (d *ExternalDirs) Paths(id int64) []string {
	paths, _ := d.get(id)
	return slices.Clone(paths)
}
