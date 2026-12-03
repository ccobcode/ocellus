package api

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// 文件区接口统一经工作空间文件系统 (fsx.FS) 执行, 与会话文件工具共用 Reach 路径解析; 沙箱模式下操作容器内文件系统.

// root 校验工作空间并打开其文件系统; 只读接口在目录尚未创建时返回 missing=true, 写接口 (create=true) 就地创建.
func (h *Handler) root(w http.ResponseWriter, r *http.Request, create bool) (root fsx.FS, missing, good bool) {
	id, valid := h.workspaceID(w, r)
	if !valid {
		return nil, false, false
	}
	root, err := h.Workspace.Files(r.Context(), id, create)
	switch {
	case err == nil:
		return root, false, true
	case !create && fsx.IsNotExist(err):
		return nil, true, true
	}
	h.failFile(w, err)
	return nil, false, false
}

// reach 解析路径对应的根与相对路径; link 为真时保留末段符号链接本身 (用于删除与移动).
func (h *Handler) reach(w http.ResponseWriter, root fsx.FS, in string, link ...bool) (fsx.Spot, bool) {
	find := root.Reach
	if len(link) > 0 && link[0] {
		find = root.ReachLink
	}
	at, err := find(in)
	if err != nil {
		h.failFile(w, err)
		return fsx.Spot{}, false
	}
	return at, true
}

func (h *Handler) failFile(w http.ResponseWriter, err error) { FileErrors.Fail(w, err) }

func (h *Handler) listFiles(w http.ResponseWriter, r *http.Request) {
	root, missing, good := h.root(w, r, false)
	if !good {
		return
	}
	rel := r.URL.Query().Get("path")
	if missing {
		if p := strings.Trim(strings.TrimSpace(rel), "/."); p != "" {
			h.failFile(w, fsx.ErrNotExist)
			return
		}
		httpx.OK(w, []fsx.Entry{})
		return
	}
	at, good := h.reach(w, root, rel)
	if !good {
		return
	}
	items, err := at.Root.List(at.Rel)
	if err != nil {
		h.failFile(w, err)
		return
	}
	for i := range items {
		items[i].Path = at.Show(items[i].Path)
	}
	httpx.OK(w, items)
}

// searchFiles 供输入框 @ 文件补全检索, 跳过 git 忽略与默认排除项.
func (h *Handler) searchFiles(w http.ResponseWriter, r *http.Request) {
	root, missing, good := h.root(w, r, false)
	if !good {
		return
	}
	if missing {
		httpx.OK(w, []fsx.Entry{})
		return
	}
	q := httpx.Query(r)
	limit, _ := q.Page(defaultSearchLimit, maxSearchLimit)
	if q.Fail(w) {
		return
	}
	items, err := root.Find(r.Context(), q.Get("q"), limit, true)
	if err != nil {
		h.failFile(w, err)
		return
	}
	httpx.OK(w, items)
}

// readFile 读取文本文件 (上限 fsx.MaxPreview), 二进制文件返回 content: null.
func (h *Handler) readFile(w http.ResponseWriter, r *http.Request) {
	root, missing, good := h.root(w, r, false)
	if !good {
		return
	}
	rel := r.URL.Query().Get("path")
	if missing {
		h.failFile(w, fsx.ErrNotExist)
		return
	}
	at, good := h.reach(w, root, rel)
	if !good {
		return
	}
	content, size, err := at.Root.ReadAll(at.Rel)
	if err != nil {
		h.failFile(w, err)
		return
	}
	out := struct {
		Path    string  `json:"path"`
		Size    int64   `json:"size"`
		Content *string `json:"content"`
	}{Path: at.Label, Size: size}
	if content != "" || size == 0 {
		out.Content = &content
	}
	httpx.OK(w, out)
}

func (h *Handler) writeFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if !httpx.DecodeLimit(w, r, &in, 8*fsx.MaxPreview) {
		return
	}
	if len(in.Content) > fsx.MaxPreview {
		h.failFile(w, fmt.Errorf("%w: over 1 MB", fsx.ErrTooLarge))
		return
	}
	root, _, good := h.root(w, r, true)
	if !good {
		return
	}
	at, good := h.reach(w, root, in.Path)
	if !good {
		return
	}
	if err := at.Root.Write(at.Rel, in.Content); err != nil {
		h.failFile(w, err)
		return
	}
	httpx.OK(w, map[string]any{"path": at.Label, "size": len(in.Content)})
}

func (h *Handler) createFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Kind != "file" && in.Kind != "dir" {
		httpx.Fail(w, http.StatusBadRequest, "request.badField", "kind must be file or dir", map[string]any{"name": "kind"})
		return
	}
	root, _, good := h.root(w, r, true)
	if !good {
		return
	}
	at, good := h.reach(w, root, in.Path)
	if !good {
		return
	}
	var err error
	if in.Kind == "dir" {
		err = at.Root.Mkdir(at.Rel)
	} else {
		err = at.Root.Create(at.Rel)
	}
	if err != nil {
		h.failFile(w, err)
		return
	}
	httpx.Status(w, http.StatusCreated, map[string]any{"path": at.Label, "kind": in.Kind})
}

// deleteFile 递归删除文件或目录, 路径缺失按成功处理.
func (h *Handler) deleteFile(w http.ResponseWriter, r *http.Request) {
	root, missing, good := h.root(w, r, false)
	if !good {
		return
	}
	if !missing {
		at, good := h.reach(w, root, r.URL.Query().Get("path"), true)
		if !good {
			return
		}
		if err := at.Root.Delete(at.Rel); err != nil {
			h.failFile(w, err)
			return
		}
	}
	httpx.OK(w, nil)
}

func (h *Handler) moveFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	root, missing, good := h.root(w, r, false)
	if !good {
		return
	}
	if missing {
		h.failFile(w, fsx.ErrNotExist)
		return
	}
	from, good := h.reach(w, root, in.From, true)
	if !good {
		return
	}
	to, good := h.reach(w, root, in.To, true)
	if !good {
		return
	}
	if from.Dir != to.Dir {
		httpx.Fail(w, http.StatusBadRequest, "file.moveAcross", "cannot move between a working directory and elsewhere; copy and delete instead", nil)
		return
	}
	if err := from.Root.Move(from.Rel, to.Rel); err != nil {
		h.failFile(w, err)
		return
	}
	httpx.OK(w, map[string]any{"from": in.From, "to": to.Label})
}

// uploadFiles 处理 multipart 批量上传 (单文件上限 fsx.MaxUpload, 同名覆盖).
func (h *Handler) uploadFiles(w http.ResponseWriter, r *http.Request) {
	// 总请求体上限 4*fsx.MaxUpload, 放宽读超时至 5 分钟
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, 4*fsx.MaxUpload)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpx.Fail(w, http.StatusRequestEntityTooLarge, "request.tooLarge", fmt.Sprintf("the request body is over %d bytes", tooBig.Limit), map[string]any{"limit": tooBig.Limit})
			return
		}
		httpx.Fail(w, http.StatusBadRequest, "request.badBody", "invalid upload request: "+err.Error(), nil)
		return
	}
	defer r.MultipartForm.RemoveAll()
	headers := r.MultipartForm.File["files"]
	if len(headers) == 0 {
		httpx.Required(w, "files")
		return
	}
	dir := ""
	if v := r.MultipartForm.Value["dir"]; len(v) > 0 {
		dir = v[0]
	}
	for _, fh := range headers { // 先全量校验再写入, 避免部分落盘
		if fh.Size > fsx.MaxUpload {
			httpx.Fail(w, http.StatusRequestEntityTooLarge, "file.uploadTooLarge", fmt.Sprintf("%s is over %d MB", fh.Filename, fsx.MaxUpload>>20),
				map[string]any{"name": fh.Filename, "max": fsx.MaxUpload >> 20})
			return
		}
		if uploadName(fh.Filename) == "" {
			httpx.Fail(w, http.StatusBadRequest, "file.badName", fmt.Sprintf("invalid file name: %q", fh.Filename), map[string]any{"name": fh.Filename})
			return
		}
	}
	root, _, good := h.root(w, r, true)
	if !good {
		return
	}
	uploaded := make([]string, 0, len(headers))
	for _, fh := range headers {
		f, err := fh.Open()
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, fsx.MaxUpload+1))
		f.Close()
		if err == nil && len(data) > fsx.MaxUpload {
			err = fmt.Errorf("%w: %s is over %d MB", fsx.ErrTooLarge, fh.Filename, fsx.MaxUpload>>20)
		}
		if err == nil {
			var at fsx.Spot
			if at, err = root.Reach(path.Join(dir, uploadName(fh.Filename))); err == nil {
				if err = at.Root.WriteFile(at.Rel, data); err == nil {
					uploaded = append(uploaded, at.Label)
				}
			}
		}
		if err != nil {
			h.failFile(w, err)
			return
		}
	}
	httpx.OK(w, map[string]any{"uploaded": uploaded})
}

// uploadName 提取上传文件名的末段 (兼容反斜杠路径), 非法时返回空串.
func uploadName(filename string) string {
	name := path.Base(strings.ReplaceAll(filename, "\\", "/"))
	if name == "." || name == ".." || name == "/" {
		return ""
	}
	return name
}

// rawFile 返回文件原始内容 (上限 fsx.MaxImage); 仅图片按扩展名设 Content-Type, 其余强制 application/octet-stream 并附沙箱 CSP 防止脚本执行.
func (h *Handler) rawFile(w http.ResponseWriter, r *http.Request) {
	rel, data, good := h.fileBytes(w, r, fsx.MaxImage)
	if !good {
		return
	}
	ctype := mime.TypeByExtension(strings.ToLower(path.Ext(rel)))
	if !strings.HasPrefix(ctype, "image/") {
		ctype = "application/octet-stream"
	}
	writeBytes(w, ctype, data)
}

// downloadFile 以附件形式下载文件 (上限 fsx.MaxDownload), 附带安全响应头.
func (h *Handler) downloadFile(w http.ResponseWriter, r *http.Request) {
	rel, data, good := h.fileBytes(w, r, fsx.MaxDownload)
	if !good {
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(path.Clean("/" + rel))})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	writeBytes(w, "application/octet-stream", data)
}

func (h *Handler) fileBytes(w http.ResponseWriter, r *http.Request, limit int64) (string, []byte, bool) {
	root, missing, good := h.root(w, r, false)
	if !good {
		return "", nil, false
	}
	rel := r.URL.Query().Get("path")
	if missing {
		h.failFile(w, fsx.ErrNotExist)
		return "", nil, false
	}
	at, good := h.reach(w, root, rel)
	if !good {
		return "", nil, false
	}
	data, err := at.Root.ReadBytes(at.Rel, limit)
	if err != nil {
		h.failFile(w, err)
		return "", nil, false
	}
	return rel, data, true
}

// writeBytes 写出原始字节, 禁止 MIME 嗅探并以沙箱 CSP 隔离执行.
func writeBytes(w http.ResponseWriter, ctype string, data []byte) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
