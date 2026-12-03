package remote

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// Call 向容器辅助程序发送单个请求并返回响应; 传输或编解码失败返回 error, 业务失败在 Response.Error 中.
type Call func(ctx context.Context, req Request) (Response, error)

// Root 实现容器内目录的 fsx.FS, 经 Call 转发至辅助程序执行.
type Root struct {
	call Call
	dir  string
}

func New(call Call, dir string) *Root { return &Root{call: call, dir: dir} }

func Fetch(ctx context.Context, call Call, url string) (*web.Page, error) {
	res, err := do(ctx, call, Request{Op: "fetch", URL: url})
	return res.Page, err
}

func do(ctx context.Context, call Call, req Request) (Response, error) {
	res, err := call(ctx, req)
	if err != nil {
		return Response{}, err
	}
	if res.Error != nil {
		return res, fsx.ErrorOf(res.Error.Kind, res.Error.Message)
	}
	return res, nil
}

func (r *Root) do(req Request) (Response, error) { return r.doCtx(context.Background(), req) }

func (r *Root) doCtx(ctx context.Context, req Request) (Response, error) {
	req.Dir = r.dir
	return do(ctx, r.call, req)
}

func (r *Root) reach(in string, link bool) (fsx.Spot, error) {
	res, err := r.do(Request{Op: "reach", Path: in, Link: link})
	if err != nil {
		return fsx.Spot{}, err
	}
	s := res.Spot
	if s == nil {
		return fsx.Spot{}, fmt.Errorf("reach %s: no answer", in)
	}
	s.Root = r
	if s.Dir != r.dir {
		s.Root = New(r.call, s.Dir)
	}
	return *s, nil
}

func (r *Root) Reach(in string) (fsx.Spot, error)     { return r.reach(in, false) }
func (r *Root) ReachLink(in string) (fsx.Spot, error) { return r.reach(in, true) }

func (r *Root) List(rel string) ([]fsx.Entry, error) {
	res, err := r.do(Request{Op: "list", Path: rel})
	return res.Entries, err
}

func (r *Root) Read(rel string, offset, limit, budget int) (string, fsx.Sum, error) {
	res, err := r.do(Request{Op: "read", Path: rel, Offset: offset, Limit: limit, Budget: budget})
	if err != nil {
		return "", fsx.Sum{}, err
	}
	var sum fsx.Sum
	if b, err := hex.DecodeString(res.Sum); err == nil && len(b) == len(sum) {
		copy(sum[:], b)
	}
	return res.Text, sum, nil
}

func (r *Root) ReadAll(rel string) (string, int64, error) {
	res, err := r.do(Request{Op: "readAll", Path: rel})
	return res.Text, res.Size, err
}

func (r *Root) File(rel string) (string, int64, error) {
	res, err := r.do(Request{Op: "file", Path: rel})
	return res.Text, res.Size, err
}

func (r *Root) ReadBytes(rel string, limit int64) ([]byte, error) {
	res, err := r.do(Request{Op: "readBytes", Path: rel, Max: limit})
	return res.Data, err
}

func (r *Root) Write(rel, content string) error { return r.WriteFile(rel, []byte(content)) }

func (r *Root) WriteFile(rel string, data []byte) error {
	_, err := r.do(Request{Op: "write", Path: rel, Data: data})
	return err
}

func (r *Root) Mkdir(rel string) error {
	_, err := r.do(Request{Op: "mkdir", Path: rel})
	return err
}

func (r *Root) Create(rel string) error {
	_, err := r.do(Request{Op: "create", Path: rel})
	return err
}

func (r *Root) Move(from, to string) error {
	_, err := r.do(Request{Op: "move", Path: from, To: to})
	return err
}

func (r *Root) Delete(rel string) error {
	_, err := r.do(Request{Op: "delete", Path: rel})
	return err
}

// Rewrite 分两步乐观并发改写: 先读取原文交给 fn, 再校验文件未变更后落盘 (冲突返回 fsx.ErrChanged).
func (r *Root) Rewrite(rel string, create bool, fn func(old []byte, existed bool) ([]byte, error)) error {
	got, err := r.do(Request{Op: "rewriteRead", Path: rel, Create: create})
	if err != nil {
		return err
	}
	next, err := fn(got.Data, got.Existed)
	if err != nil {
		return err
	}
	_, err = r.do(Request{Op: "rewriteWrite", Path: rel, Create: create, Existed: got.Existed, Sum: fsx.SumOf(got.Data).Hex(), Data: next})
	return err
}

func (r *Root) Glob(ctx context.Context, pattern, rel string, gitignore bool) ([]fsx.Entry, string, error) {
	res, err := r.doCtx(ctx, Request{Op: "glob", Pattern: pattern, Path: rel, GitIgnore: gitignore})
	return res.Entries, res.Notice, err
}

func (r *Root) Grep(ctx context.Context, o fsx.GrepOptions) ([]fsx.GrepFile, string, error) {
	res, err := r.doCtx(ctx, Request{Op: "grep", Grep: &o})
	return res.Grep, res.Notice, err
}

func (r *Root) Find(ctx context.Context, query string, limit int, gitignore bool) ([]fsx.Entry, error) {
	res, err := r.doCtx(ctx, Request{Op: "find", Query: query, Limit: limit, GitIgnore: gitignore})
	return res.Entries, err
}

var _ fsx.FS = (*Root)(nil)
var _ fsx.FS = (*fsx.Root)(nil)
