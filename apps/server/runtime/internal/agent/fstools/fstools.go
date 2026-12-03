// Package fstools 提供工作空间文件工具 (Read, Glob, Grep, Write, Edit), 经 workspace.Reach 与 tool.Env.LastSeen 访问工作空间.
package fstools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

func Register(reg *tool.Registry) error {
	for _, d := range []tool.Def{readFile(), globFiles(), grepFiles(), writeFile(), editFile()} {
		if err := reg.Register(d); err != nil {
			return err
		}
	}
	return nil
}

type readInput struct {
	FilePath string `json:"file_path" jsonschema:"The path to the file to read: absolute, or relative to the default working directory"`
	Offset   int    `json:"offset,omitempty" jsonschema:"The line number to start reading from. Only provide if the file is too large to read at once"`
	Limit    int    `json:"limit,omitempty" jsonschema:"The number of lines to read. Only provide if the file is too large to read at once."`
	Pages    string `json:"pages,omitempty" jsonschema:"Page range for PDF files (e.g., \"1-5\", \"3\", \"10-20\"). Only applicable to PDF files. Maximum 20 pages per request."`
}

func readFile() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Read",
		Description: "Reads a file from the local filesystem.\n" +
			"- `file_path` is absolute, or relative to the default working directory.\n" +
			"- Reads up to 2000 lines by default; when it stops before the end of the file, the result says where to continue with `offset`. Each line is the line number, a tab, then the verbatim file content; lines over 2000 characters are clipped.\n" +
			"- When you already know which part of the file you need, only read that part. This can be important for larger files.\n" +
			"- Reads images (PNG, JPG, GIF, WebP) and presents them visually. Reads PDFs, via the `pages` parameter (e.g. \"1-5\", max 20 pages/request; required for PDFs over 10 pages).\n" +
			"- Reading a directory or a missing file returns an error.\n" +
			"- Do NOT re-read a file you just edited to verify — Edit/Write would have errored if the change failed, and the harness tracks file state for you.",
		ReadOnly: true,
	}, func(ctx context.Context, env tool.Env, a readInput) tool.Result {
		at, err := workspace.Reach(env.Workspace(), a.FilePath)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		if mt := tool.MediaTypeOf(a.FilePath); mt != "" {
			limit := int64(fsx.MaxImage)
			if mt == "application/pdf" {
				limit = pdfSource
			}
			data, err := at.Root.ReadBytes(at.Rel, limit)
			if err != nil {
				return tool.Errorf("%v", err)
			}
			var res tool.Result
			if mt == "application/pdf" {
				res = readPDF(ctx, env.Workspace(), at, data, a.Pages)
			} else if err := tool.CheckMedia(a.FilePath, mt, data); err != nil {
				return tool.Errorf("%v", err)
			} else {
				res = attach(env.Workspace(), mt, data, fmt.Sprintf("%s (%s, %d bytes)", at.Label, mt, len(data)))
			}
			if !res.IsError {
				res.Seen = seenFile(at, fsx.SumOf(data))
			}
			return res
		}
		text, sum, err := at.Root.Read(at.Rel, a.Offset, a.Limit, env.OutputLimit())
		if err != nil {
			return tool.Errorf("%v", err)
		}
		res := tool.Text(text)
		res.Seen = seenFile(at, sum)
		return res
	})
}

const searchScope = "In glob patterns ** spans directories and {ts,tsx} matches any one alternative; a pattern without a slash (*.go) matches file names at any depth, one with a slash (src/**/*.ts) matches the path relative to the searched directory. " +
	"Directory searches skip version-control and dependency directories (.git, node_modules and the like), OS metadata files and files ignored by git, unless path points inside such a directory."

type globInput struct {
	Pattern string `json:"pattern" jsonschema:"The glob pattern to match files against"`
	Path    string `json:"path,omitempty" jsonschema:"The directory to search in. If not specified, the default working directory will be used. IMPORTANT: Omit this field to use the default directory. DO NOT enter \"undefined\" or \"null\" - simply omit it for the default behavior. Must be a valid directory path if provided."`
}

func globFiles() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Glob",
		Description: "Fast file pattern matching. Supports glob patterns like \"**/*.js\" or \"src/**/*.ts\". Returns matching file paths sorted by modification time, newest first.\n" +
			"- " + searchScope,
		ReadOnly: true,
	}, func(ctx context.Context, env tool.Env, a globInput) tool.Result {
		at, err := workspace.Reach(env.Workspace(), a.Path)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		items, notice, err := at.Root.Glob(ctx, a.Pattern, at.Rel, true)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		if len(items) == 0 {
			return tool.Text(withNotice("No files found", notice))
		}
		rows := make([]string, len(items))
		for i, it := range items {
			rows[i] = fmt.Sprintf("%s (%d bytes)", at.Show(it.Path), it.Size)
		}
		shown := fit(rows, env.OutputLimit()-outputReserve)
		out := strings.Join(shown, "\n")
		if len(shown) < len(rows) {
			out += "\n(Results are truncated. Consider using a more specific path or pattern.)"
		}
		return tool.Text(withNotice(out, notice))
	})
}

func changed(out string, c *change, seen *tool.Seen) tool.Result {
	res := tool.Text(out)
	res.Display, _ = json.Marshal(c)
	res.Seen = seen
	return res
}

type writeInput struct {
	FilePath string `json:"file_path" jsonschema:"The path to the file to write: absolute, or relative to the default working directory"`
	Content  string `json:"content" jsonschema:"The content to write to the file"`
}

func writeFile() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Write",
		Description: "Writes a file to the local filesystem, overwriting if one exists. Creates missing parent directories.\n" +
			"When to use: creating a new file, or fully replacing one you've already Read. Overwriting an existing file you haven't Read will fail. For partial changes, use Edit instead.",
	}, func(ctx context.Context, env tool.Env, a writeInput) tool.Result {
		at, err := workspace.Reach(env.Workspace(), a.FilePath)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		next := []byte(a.Content)
		var c *change
		err = at.Root.Rewrite(at.Rel, true, func(old []byte, existed bool) ([]byte, error) {
			if existed {
				if err := checkSeen(ctx, env, at, old); err != nil {
					return nil, err
				}
			}
			c = diffOf(at.Label, old, next, !existed)
			return next, nil
		})
		if err != nil {
			return tool.Errorf("%v", err)
		}
		seen := seenFile(at, fsx.SumOf(next))
		if c.Created {
			return changed("File created successfully at: "+at.Label, c, seen)
		}
		return changed("The file "+at.Label+" has been updated successfully.", c, seen)
	})
}

type replacement struct {
	Old string `json:"old_string" jsonschema:"The text to replace"`
	New string `json:"new_string" jsonschema:"The text to replace it with (must be different from old_string)"`
	All bool   `json:"replace_all,omitempty" jsonschema:"Replace all occurrences of old_string (default false)"`
}

func (r replacement) apply(src string) (string, error) {
	switch {
	case r.Old == "":
		return "", errors.New("old_string is empty: use Write to create a file or replace a whole file")
	case r.Old == r.New:
		return "", errors.New("No changes to make: old_string and new_string are exactly the same.")
	}
	n := strings.Count(src, r.Old)
	switch {
	case n == 0:
		return "", fmt.Errorf("String to replace not found in file.\nString: %s", r.Old)
	case n > 1 && !r.All:
		return "", fmt.Errorf("Found %d matches of the string to replace, but replace_all is false. To replace all occurrences, set replace_all to true. "+
			"To replace only one occurrence, please provide more context to uniquely identify the instance.\nString: %s", n, r.Old)
	case r.All:
		return strings.ReplaceAll(src, r.Old, r.New), nil
	}
	return strings.Replace(src, r.Old, r.New, 1), nil
}

type editInput struct {
	FilePath string `json:"file_path" jsonschema:"The path to the file to modify: absolute, or relative to the default working directory"`
	replacement
}

func editFile() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Edit",
		Description: "Performs exact string replacement in a file.\n" +
			"- You must Read the file in this session before editing, or the call will fail.\n" +
			"- `old_string` must match the file exactly, including indentation, and be unique — the edit fails otherwise. Strip the Read line prefix (line number + tab) before matching.\n" +
			"- `replace_all: true` replaces every occurrence instead.",
	}, func(ctx context.Context, env tool.Env, a editInput) tool.Result {
		at, err := workspace.Reach(env.Workspace(), a.FilePath)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		var c *change
		var next []byte
		err = at.Root.Rewrite(at.Rel, false, func(old []byte, _ bool) ([]byte, error) {
			if err := checkSeen(ctx, env, at, old); err != nil {
				return nil, err
			}
			out, err := a.apply(string(old))
			if err != nil {
				return nil, err
			}
			next = []byte(out)
			c = diffOf(at.Label, old, next, false)
			return next, nil
		})
		if err != nil {
			return tool.Errorf("%v", err)
		}
		seen := seenFile(at, fsx.SumOf(next))
		if a.All {
			return changed("The file "+at.Label+" has been updated. All occurrences were successfully replaced.", c, seen)
		}
		return changed("The file "+at.Label+" has been updated successfully.", c, seen)
	})
}

// outputReserve 为 Glob/Grep 结果首尾说明预留的字符预算.
const outputReserve = 400

// fit 按字符预算截取 rows 前缀, 至少保留首行.
func fit(rows []string, budget int) []string {
	used := 0
	for i, r := range rows {
		if used += utf8.RuneCountInString(r) + 1; used > budget && i > 0 {
			return rows[:i]
		}
	}
	return rows
}

func withNotice(out, notice string) string {
	if notice == "" {
		return out
	}
	return strings.TrimRight(out, "\n") + "\n(Results are incomplete: " + notice + ")"
}
