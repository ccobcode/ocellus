// Package remote 将沙箱模式下的文件操作与网页抓取经 JSON 请求转发至容器辅助程序 (cmd/ocellus-workspace) 执行.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// Request 表示发往容器辅助程序的单次文件或网页抓取操作.
type Request struct {
	Op        string           `json:"op"`
	Dir       string           `json:"dir,omitempty"`
	Path      string           `json:"path,omitempty"`
	To        string           `json:"to,omitempty"`
	Link      bool             `json:"link,omitempty"`
	Offset    int              `json:"offset,omitempty"`
	Limit     int              `json:"limit,omitempty"`
	Budget    int              `json:"budget,omitempty"`
	Max       int64            `json:"max,omitempty"`
	Data      []byte           `json:"data,omitempty"`
	Create    bool             `json:"create,omitempty"`
	Existed   bool             `json:"existed,omitempty"`
	Sum       string           `json:"sum,omitempty"`
	Pattern   string           `json:"pattern,omitempty"`
	Query     string           `json:"query,omitempty"`
	GitIgnore bool             `json:"gitignore,omitempty"`
	Grep      *fsx.GrepOptions `json:"grep,omitempty"`
	URL       string           `json:"url,omitempty"`
}

// Response 表示单次远程操作结果; 业务失败填入 Error (Kind 对应 fsx.KindOf).
type Response struct {
	Error   *Error         `json:"error,omitempty"`
	Spot    *fsx.Spot      `json:"spot,omitempty"`
	Entries []fsx.Entry    `json:"entries,omitempty"`
	Grep    []fsx.GrepFile `json:"grep,omitempty"`
	Text    string         `json:"text,omitempty"`
	Data    []byte         `json:"data,omitempty"`
	Sum     string         `json:"sum,omitempty"`
	Size    int64          `json:"size,omitempty"`
	Existed bool           `json:"existed,omitempty"`
	Notice  string         `json:"notice,omitempty"`
	Page    *web.Page      `json:"page,omitempty"`
}

type Error struct {
	Kind    string `json:"kind,omitempty"`
	Message string `json:"message"`
}

// Serve 从 in 读取单条请求并写出响应 (用于容器辅助程序).
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var req Request
	if err := json.NewDecoder(in).Decode(&req); err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	return json.NewEncoder(out).Encode(Handle(ctx, req))
}

func Handle(ctx context.Context, req Request) Response {
	res, err := handle(ctx, req)
	if err != nil {
		res = Response{Error: &Error{Kind: fsx.KindOf(err), Message: err.Error()}}
	}
	return res
}

func handle(ctx context.Context, q Request) (Response, error) {
	if q.Op == "fetch" {
		page, err := web.Get(ctx, q.URL)
		return Response{Page: page}, err
	}
	root, err := fsx.New(q.Dir)
	if err != nil {
		return Response{}, err
	}
	switch q.Op {
	case "reach":
		find := root.Reach
		if q.Link {
			find = root.ReachLink
		}
		at, err := find(q.Path)
		if err != nil {
			return Response{}, err
		}
		return Response{Spot: &at}, nil
	case "list":
		items, err := root.List(q.Path)
		return Response{Entries: items}, err
	case "read":
		text, sum, err := root.Read(q.Path, q.Offset, q.Limit, q.Budget)
		return Response{Text: text, Sum: sum.Hex()}, err
	case "readAll":
		text, size, err := root.ReadAll(q.Path)
		return Response{Text: text, Size: size}, err
	case "file":
		text, size, err := root.File(q.Path)
		return Response{Text: text, Size: size}, err
	case "readBytes":
		data, err := root.ReadBytes(q.Path, q.Max)
		return Response{Data: data}, err
	case "write":
		return Response{}, root.WriteFile(q.Path, q.Data)
	case "mkdir":
		return Response{}, root.Mkdir(q.Path)
	case "create":
		return Response{}, root.Create(q.Path)
	case "move":
		return Response{}, root.Move(q.Path, q.To)
	case "delete":
		return Response{}, root.Delete(q.Path)
	case "rewriteRead":
		var res Response
		err := root.Rewrite(q.Path, q.Create, func(old []byte, existed bool) ([]byte, error) {
			res.Data, res.Existed = old, existed
			return nil, errRead
		})
		if errors.Is(err, errRead) {
			err = nil
		}
		return res, err
	case "rewriteWrite":
		// 校验文件存在性与摘要未变更后再写入
		return Response{}, root.Rewrite(q.Path, q.Create, func(old []byte, existed bool) ([]byte, error) {
			if existed != q.Existed || (existed && fsx.SumOf(old).Hex() != q.Sum) {
				return nil, fsx.ErrChanged
			}
			return q.Data, nil
		})
	case "glob":
		items, notice, err := root.Glob(ctx, q.Pattern, q.Path, q.GitIgnore)
		return Response{Entries: items, Notice: notice}, err
	case "grep":
		if q.Grep == nil {
			return Response{}, errors.New("grep without options")
		}
		files, notice, err := root.Grep(ctx, *q.Grep)
		return Response{Grep: files, Notice: notice}, err
	case "find":
		items, err := root.Find(ctx, q.Query, q.Limit, q.GitIgnore)
		return Response{Entries: items}, err
	}
	return Response{}, fmt.Errorf("unknown operation %q", q.Op)
}

// errRead 中断 rewriteRead 回调, 仅读取原文不落盘.
var errRead = errors.New("read only")
