package workspace

import "github.com/ccobcode/ocellus/runtime/internal/editor/fsx"

// reportingFS 包装 fsx.FS, 在写, 新建, 移动, 删除与改写成功后触发变更回调;
// 写入口均经 Reach/ReachLink 取落点再写其 Root, 故落点的 Root 同样包装.
type reportingFS struct {
	fsx.FS
	changed func()
}

func (f reportingFS) spot(at fsx.Spot, err error) (fsx.Spot, error) {
	if err == nil && at.Root != nil {
		at.Root = reportingFS{FS: at.Root, changed: f.changed}
	}
	return at, err
}

func (f reportingFS) Reach(in string) (fsx.Spot, error)     { return f.spot(f.FS.Reach(in)) }
func (f reportingFS) ReachLink(in string) (fsx.Spot, error) { return f.spot(f.FS.ReachLink(in)) }

func (f reportingFS) after(err error) error {
	if err == nil {
		f.changed()
	}
	return err
}

func (f reportingFS) Write(rel, content string) error { return f.after(f.FS.Write(rel, content)) }

func (f reportingFS) WriteFile(rel string, data []byte) error {
	return f.after(f.FS.WriteFile(rel, data))
}

func (f reportingFS) Mkdir(rel string) error     { return f.after(f.FS.Mkdir(rel)) }
func (f reportingFS) Create(rel string) error    { return f.after(f.FS.Create(rel)) }
func (f reportingFS) Move(from, to string) error { return f.after(f.FS.Move(from, to)) }
func (f reportingFS) Delete(rel string) error    { return f.after(f.FS.Delete(rel)) }

func (f reportingFS) Rewrite(rel string, create bool, fn func(old []byte, existed bool) ([]byte, error)) error {
	return f.after(f.FS.Rewrite(rel, create, fn))
}
