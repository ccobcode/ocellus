package harness

import (
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// 输入附带的文件: 清单写进 <ocellus-attachments>, 图片与 PDF 另附 media (送达时冻结的副本; 没有副本的按原路径) 交给模型直接看,
// 其余让模型用 Read 读.
func TestAttachmentsListFilesAndAttachMedia(t *testing.T) {
	const up = "/home/u/.ocellus/workspaces/1/uploads/x/"
	in := &session.Input{Kind: session.InputUser, Text: "看看", Attachments: []session.Attachment{
		{Path: up + "a.png", Snapshot: "/home/u/.ocellus/workspaces/1/media/aa.png"}, {Path: up + "data.csv"},
		{Path: up + "r.pdf"}, {Path: "notes.txt"},
	}}
	parts := attachmentContext{}.attach(context.Background(), &Occasion{Moment: RoundInput, Input: in}).Parts
	if len(parts) != 2 {
		t.Fatalf("清单, media: %+v", parts)
	}
	var el ocellusAttachments
	err := xml.Unmarshal([]byte(parts[0].Text), &el)
	list := el.List
	if err != nil || !strings.Contains(list, "- "+up+"data.csv (read it with Read)") || !strings.Contains(list, "- "+up+"a.png (attached to this message)") ||
		!strings.Contains(list, "- notes.txt (read it with Read)") {
		t.Fatalf("清单: %s", parts[0].Text)
	}
	if m := parts[1].Media; parts[1].Type != "media" || len(m) != 2 || m[0].Path != "/home/u/.ocellus/workspaces/1/media/aa.png" || m[0].MediaType != "image/png" ||
		m[1].Path != up+"r.pdf" || m[1].MediaType != "application/pdf" {
		t.Fatalf("media: %+v", parts[1])
	}
	if p := (attachmentContext{}).attach(context.Background(), &Occasion{Input: &session.Input{Text: "hi"}}).Parts; len(p) != 0 {
		t.Fatalf("没有附件不附: %+v", p)
	}
}

// boxWorkspace 是有目录与执行环境的工作空间: 工作目录 root, 工作空间目录 ocellusDir (为空时用 root).
type boxWorkspace struct {
	root, ocellus *fsx.Root
	box           *sandbox.Box
}

func (w boxWorkspace) Root() *fsx.Root { return w.root }
func (w boxWorkspace) Ocellus() *fsx.Root {
	if w.ocellus == nil {
		return w.root
	}
	return w.ocellus
}
func (w boxWorkspace) OcellusPath(rel string) string {
	return filepath.Join(w.Ocellus().Dir, filepath.FromSlash(rel))
}
func (w boxWorkspace) Box() *sandbox.Box { return w.box }
func (w boxWorkspace) Files() fsx.FS {
	if w.root == nil {
		return nil
	}
	return w.root
}
func (boxWorkspace) Fetch(ctx context.Context, url string) (*web.Page, error) {
	return web.Get(ctx, url)
}

type boxWorkspaces struct {
	testWorkspaces
	ws boxWorkspace
}

func (w boxWorkspaces) Open(context.Context, int64) (tool.Workspace, error) { return w.ws, nil }

// mediaModel 接受图片与 PDF, 记下每次请求.
type mediaModel struct {
	scriptModel
	mu   sync.Mutex
	reqs []loop.Request
}

func (m *mediaModel) Resolve(context.Context, string) (loop.Profile, error) {
	return loop.Profile{Model: "fake", Window: 200_000, Images: true, PDF: true}, nil
}

func (m *mediaModel) Stream(ctx context.Context, req loop.Request, ev func(loop.Event) error) (loop.Reply, error) {
	if !titleRequest(req) {
		m.mu.Lock()
		m.reqs = append(m.reqs, req)
		m.mu.Unlock()
	}
	return m.scriptModel.Stream(ctx, req, ev)
}

// 附件在送达时冻结: 图片冻结成工作空间目录里的快照, 交给模型的是快照 (在宿主机上读), 送出之后改原文件模型看到的不变;
// 普通文件让会话按原路径读 (默认目录之外的写绝对路径).
func TestAttachmentsAreFrozenWhenSent(t *testing.T) {
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ocellusDir, err := fsx.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	for p, data := range map[string]string{
		filepath.Join(work, "a.png"): png, filepath.Join(work, "notes.txt"): "in",
		filepath.Join(outside, "b.png"): png + "b", filepath.Join(outside, "c.txt"): "out",
	} {
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sockDir, err := os.MkdirTemp("/tmp", "ocellusdk") // unix socket 的路径有长度上限
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "d.sock")
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	box, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeDocker, Dir: work, DockerSocket: socket})
	if err != nil {
		t.Fatal(err)
	}
	root, err := fsx.New(work)
	if err != nil {
		t.Fatal(err)
	}
	m := &mediaModel{scriptModel: *okModel("ok")}
	e, _ := newConsoleEnv(t, openDB(t), m, boxWorkspaces{ws: boxWorkspace{root: root, ocellus: ocellusDir, box: box}}, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "看", Attachments: []string{"a.png", "notes.txt", filepath.Join(outside, "b.png"), filepath.Join(outside, "c.txt")}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(work, "a.png"), filepath.Join(outside, "b.png")} {
		if err := os.WriteFile(p, []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.waitRoundsDone(t, s.ID, 1)

	m.mu.Lock()
	defer m.mu.Unlock()
	var list string
	var media []loop.Media
	for _, msg := range m.reqs[0].Messages {
		for _, p := range msg.Parts {
			if strings.Contains(p.Text, "Files the user attached:") {
				list = p.Text
			}
			if p.Type == "media" {
				media = p.Media
			}
		}
	}
	if len(media) != 2 || string(media[0].Data) != png || string(media[1].Data) != png+"b" ||
		!strings.HasPrefix(media[0].Path, filepath.Join(ocellusDir.Dir, layout.Media)+"/") || !strings.HasPrefix(media[1].Path, filepath.Join(ocellusDir.Dir, layout.Media)+"/") {
		t.Fatalf("图片冻结成快照, 交给模型的是送出时的内容: %+v", media)
	}
	if !strings.Contains(list, "- notes.txt (read it with Read)") || !strings.Contains(list, "- "+filepath.Join(outside, "c.txt")+" (read it with Read)") {
		t.Fatalf("清单: %s", list)
	}

	if err := e.h.Send(ctx, s.ID, SendParams{Text: "x", Attachments: []string{filepath.Join(outside, "none.png")}}); !errors.Is(err, ErrBadAttachment) {
		t.Fatalf("不存在的附件照样拒绝: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "fake.png"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "x", Attachments: []string{"fake.png"}}); !errors.Is(err, ErrBadAttachment) {
		t.Fatalf("内容不是图片的拒绝: %v", err)
	}
}

// 工具结果附带的图片在结果产生时冻结: 工作空间里的路径 (插件工具给的) 冻结成工作空间目录里的快照, 已经是快照的原样, 读不到的原样留着.
func TestToolResultMediaIsFrozenWhenTheResultArrives(t *testing.T) {
	work := t.TempDir()
	ocellusDir, err := fsx.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	if err := os.WriteFile(filepath.Join(work, "shot.png"), []byte(png), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := fsx.New(work)
	if err != nil {
		t.Fatal(err)
	}
	ws := boxWorkspace{root: root, ocellus: ocellusDir}
	snap, err := tool.SaveMedia(ws, "image/png", []byte(png+"x"))
	if err != nil {
		t.Fatal(err)
	}
	got := resultMedia(ws, []tool.Media{{Path: "shot.png", MediaType: "image/png"}, snap, {Path: "gone.png", MediaType: "image/png"}})
	if len(got) != 3 || !strings.HasPrefix(got[0].Path, filepath.Join(ocellusDir.Dir, layout.Media)+"/") || got[1].Path != snap.Path || got[2].Path != "gone.png" {
		t.Fatalf("%+v", got)
	}
	if err := os.WriteFile(filepath.Join(work, "shot.png"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, ok := tool.MediaSnapshot(ws, got[0].Path)
	if !ok {
		t.Fatalf("快照的路径认得出: %s", got[0].Path)
	}
	if data, err := ocellusDir.ReadBytes(rel, fsx.MaxImage); err != nil || string(data) != png {
		t.Fatalf("快照是产生时的内容: %q %v", data, err)
	}
}
