package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// attachmentContext 贡献输入附带的文件清单 (<ocellus-attachments>) 及图片/PDF 冻结快照 (media 片段).
type attachmentContext struct{}

const attachmentsSource = "attachments"

func (c attachmentContext) register(l *lifecycle) { l.on(RoundInput, attachmentsSource, c.attach) }

// attachedFile 记于 origin.state, 供控制台展示附件条目.
type attachedFile struct {
	Path  string `json:"path"`
	Media bool   `json:"media"`
}

type attachedFiles struct {
	Files []attachedFile `json:"files"`
}

// attachedPaths 从消息的附件 origin.state 提取附件路径列表.
func attachedPaths(m *session.Message) []string {
	var parts []loop.Part
	if json.Unmarshal(m.Parts, &parts) != nil {
		return nil
	}
	for _, p := range parts {
		if p.Origin == nil || p.Origin.Source != attachmentsSource || p.Origin.State == nil {
			continue
		}
		var state attachedFiles
		if json.Unmarshal(p.Origin.State, &state) != nil {
			return nil
		}
		out := make([]string, 0, len(state.Files))
		for _, f := range state.Files {
			out = append(out, f.Path)
		}
		return out
	}
	return nil
}

func (attachmentContext) attach(_ context.Context, o *Occasion) Contribution {
	if len(o.Input.Attachments) == 0 {
		return Contribution{}
	}
	var b strings.Builder
	b.WriteString("Files the user attached:")
	var media []loop.Media
	var state attachedFiles
	for _, a := range o.Input.Attachments {
		mt := tool.MediaTypeOf(a.Path)
		state.Files = append(state.Files, attachedFile{Path: a.Path, Media: mt != ""})
		switch {
		case mt != "":
			// 优先读取冻结快照, 缺失时回退原路径
			media = append(media, loop.Media{Path: cmp.Or(a.Snapshot, a.Path), MediaType: mt, Pages: a.Pages})
			fmt.Fprintf(&b, "\n- %s (attached to this message)", a.Path)
		default:
			fmt.Fprintf(&b, "\n- %s (read it with Read)", a.Path)
		}
	}
	parts := []loop.Part{textPart(ocellusAttachments{List: b.String()})}
	if len(media) > 0 {
		parts = append(parts, loop.Part{Type: "media", Media: media})
	}
	return Contribution{Parts: parts, State: state}
}

// checkAttachments 校验并去重附件 (上限 MaxAttachments, 经 workspace.Reach 解析), 同时将图片与 PDF 冻结为快照.
func (h *Harness) checkAttachments(ctx context.Context, s *session.Session, paths []string) ([]session.Attachment, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > MaxAttachments {
		return nil, fmt.Errorf("%w: at most %d", ErrBadAttachment, MaxAttachments)
	}
	ws, err := h.workspaces.Open(ctx, s.WorkspaceID)
	if err != nil || ws.Files() == nil {
		return nil, fmt.Errorf("%w: the workspace is not available", ErrBadAttachment)
	}
	seen := map[string]bool{}
	var out []session.Attachment
	for _, p := range paths {
		a, err := freezeAttachment(ws, p, seen)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrBadAttachment, p, err)
		}
		if a != nil {
			out = append(out, *a)
		}
	}
	return out, nil
}

func freezeAttachment(ws tool.Workspace, p string, seen map[string]bool) (*session.Attachment, error) {
	at, err := workspace.Reach(ws, p)
	if err != nil {
		return nil, err
	}
	if _, _, err := at.Root.File(at.Rel); err != nil {
		return nil, err
	}
	if seen[at.Label] {
		return nil, nil
	}
	seen[at.Label] = true
	a := &session.Attachment{Path: at.Label}
	if mt := tool.MediaTypeOf(at.Label); mt != "" {
		m, err := freezeMedia(ws, at, mt)
		if err != nil {
			return nil, err
		}
		a.Snapshot, a.Pages = m.Path, m.Pages
	}
	return a, nil
}

func freezeMedia(ws tool.Workspace, at fsx.Spot, mediaType string) (tool.Media, error) {
	limit := int64(fsx.MaxImage)
	if mediaType == "application/pdf" {
		limit = fsx.MaxPDF
	}
	data, err := at.Root.ReadBytes(at.Rel, limit)
	if err == nil {
		err = tool.CheckMedia(at.Label, mediaType, data)
	}
	if err != nil {
		return tool.Media{}, err
	}
	return tool.SaveMedia(ws, mediaType, data)
}

// resultMedia 冻结工具结果中的非快照媒体 (如插件返回的工作空间路径); 已有快照或读取失败的保留原路径.
func resultMedia(ws tool.Workspace, in []tool.Media) []loop.Media {
	var out []loop.Media
	for _, m := range in {
		if _, frozen := tool.MediaSnapshot(ws, m.Path); !frozen {
			if at, err := workspace.Reach(ws, m.Path); err == nil {
				if frozen, err := freezeMedia(ws, at, m.MediaType); err == nil {
					m = frozen
				}
			}
		}
		out = append(out, loop.Media{Path: m.Path, MediaType: m.MediaType, Pages: m.Pages})
	}
	return out
}
