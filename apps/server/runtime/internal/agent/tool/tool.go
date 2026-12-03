// Package tool 定义无状态工具契约与注册表, 运行时通过 Env 绑定当前会话与工作空间.
package tool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

type Workspace = workspace.Workspace

// Env 提供工具执行时的会话上下文, 将领域工具访问范围限定在所属工作空间内.
type Env interface {
	SessionID() int64
	WorkspaceID() int64
	Workspace() Workspace
	// OutputLimit 为单次工具结果的字符预算; 超出部分由 loop 截断.
	OutputLimit() int
	// LastSeen 返回当前会话最近一次读取或写入该规范路径的内容摘要 (含同批次先前完成的调用), 供 Write/Edit 校验先读后写.
	LastSeen(ctx context.Context, path string) (sum string, ok bool, err error)
	// PublishOutput 在前台工具执行期间向订阅流推送输出尾部快照 (不落库).
	PublishOutput(ctx context.Context, output string)
}

// Seen 记录调用读写的规范文件路径与整份内容 SHA-256, 随结果落库但不发给模型.
type Seen struct {
	Path string
	Sum  string
}

type Wait struct {
	Kind string
	IDs  []int64
}

type Result struct {
	Output  string
	IsError bool
	// Attach 附在同批工具结果之后交付模型, 不受输出上限约束且对 PostToolUse hook 不可见 (如 Skill 全文).
	Attach string
	// Media 附带图片与 PDF 快照供模型直读; 插件返回的工作空间路径由 Harness 冻结.
	Media []Media
	// Pending 非空时挂起工具调用, 等待 Harness 恢复.
	Pending *Wait
	// Display 为控制台结构化展示载荷 (如文件 diff), 不发给模型.
	Display json.RawMessage
	Seen    *Seen
	// EndRound 为 true 时在本批结果落库后自然结束本轮 (如 FormDone).
	EndRound bool
}

// Media 描述附带的图片或 PDF 快照; Pages 为 PDF 页数 (估算上下文用, 未知为 0).
type Media struct {
	Path      string
	MediaType string
	Pages     int
}

// PDFConfig 返回无状态且离线的 pdfcpu 配置.
func PDFConfig() *model.Configuration {
	conf := model.NewStatelessConfiguration()
	conf.Offline = true
	return conf
}

func PDFPages(ctx context.Context, data []byte) (int, error) {
	return api.PageCount(ctx, bytes.NewReader(data), PDFConfig())
}

var mediaExtensions = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "application/pdf": ".pdf",
}

// SaveMedia 按 SHA-256 去重冻结图片或 PDF 至工作空间 media/ 目录, 返回会话侧快照路径.
func SaveMedia(ws Workspace, mediaType string, data []byte) (Media, error) {
	ext, ok := mediaExtensions[mediaType]
	if !ok {
		return Media{}, fmt.Errorf("not an image or PDF the model can read: %s", mediaType)
	}
	if ws == nil || ws.Ocellus() == nil {
		return Media{}, errors.New("the current workspace has no usable directory")
	}
	sum := sha256.Sum256(data)
	rel := layout.Media + "/" + hex.EncodeToString(sum[:]) + ext
	if _, _, err := ws.Ocellus().File(rel); err != nil {
		if err := ws.Ocellus().WriteFile(rel, data); err != nil {
			return Media{}, err
		}
	}
	m := Media{Path: ws.OcellusPath(rel), MediaType: mediaType}
	if mediaType == "application/pdf" {
		m.Pages, _ = PDFPages(context.Background(), data)
	}
	return m, nil
}

// MediaSnapshot 识别 SaveMedia 生成的快照路径并返回工作空间内相对路径.
func MediaSnapshot(ws Workspace, p string) (rel string, ok bool) {
	if ws == nil || ws.Ocellus() == nil {
		return "", false
	}
	rest, ok := strings.CutPrefix(p, ws.OcellusPath(layout.Media))
	if !ok || len(rest) < 2 || rest[0] != '/' && rest[0] != filepath.Separator || strings.ContainsAny(rest[1:], `/\`) {
		return "", false
	}
	return layout.Media + "/" + rest[1:], true
}

// CheckMedia 按内容魔数校验图片格式与声明类型一致; PDF 直接放行.
func CheckMedia(name, mediaType string, data []byte) error {
	if mediaType == "application/pdf" {
		return nil
	}
	if got := http.DetectContentType(data); got != mediaType {
		return fmt.Errorf("the content of %s is not a %s image (it is %s)", name, mediaType, got)
	}
	return nil
}

// MediaTypeOf 按扩展名返回模型可直读的媒体类型, 其余返回空串.
func MediaTypeOf(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	}
	return ""
}

func Text(s string) Result { return Result{Output: s} }

func Errorf(format string, args ...any) Result {
	return Result{Output: fmt.Sprintf(format, args...), IsError: true}
}

type Def struct {
	Name        string
	Description string
	Schema      json.RawMessage
	// ReadOnly 工具在同一批次内并发执行.
	ReadOnly bool
	// Concurrent 使同批内连续的同类调用并发执行 (如 SessionSpawn).
	Concurrent bool
	// Timeout 为工具声明超时; 0 采用 harness 默认值, 受全局上限约束.
	Timeout time.Duration
	// NoTimeout 跳过单次工具超时, 仅受单轮超时约束.
	NoTimeout bool
	Call      func(ctx context.Context, env Env, input json.RawMessage) Result
}

var (
	builtinName = regexp.MustCompile(`^[A-Z][A-Za-z]*$`)
	pluginName  = regexp.MustCompile(`^[a-z][a-z0-9-]*__[a-z][a-z0-9_]*$`)
)

// PluginName 生成规范插件工具名 <plugin>__<tool>.
func PluginName(plugin, short string) string { return plugin + "__" + short }

// MCPPrefix 为外部 MCP 工具名前缀 (不进入 Registry).
const MCPPrefix = "mcp__"

type Registry struct {
	mu   sync.RWMutex
	defs map[string]Def
}

func NewRegistry() *Registry { return &Registry{defs: map[string]Def{}} }

// Register 校验并注册单个工具 (内置驼峰名或 <plugin>__<tool>), 重名报错.
func (r *Registry) Register(d Def) error {
	d, err := normalize(d)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.defs[d.Name]; dup {
		return fmt.Errorf("tool %s is registered twice", d.Name)
	}
	r.defs[d.Name] = d
	return nil
}

func normalize(d Def) (Def, error) {
	if !builtinName.MatchString(d.Name) && !pluginName.MatchString(d.Name) {
		return d, fmt.Errorf("invalid tool name %q: a built-in tool is a CamelCase name of letters starting with an uppercase letter, a plugin tool is <plugin>__<tool>", d.Name)
	}
	if d.Call == nil {
		return d, fmt.Errorf("tool %s has no implementation", d.Name)
	}
	if len(d.Schema) == 0 {
		d.Schema = json.RawMessage(`{"type":"object"}`)
	}
	return d, nil
}

// Replace 原子替换全量工具集; 任一项不合规或重名时整体拒绝并保持原状.
func (r *Registry) Replace(defs []Def) error {
	next := make(map[string]Def, len(defs))
	for _, d := range defs {
		d, err := normalize(d)
		if err != nil {
			return err
		}
		if _, dup := next[d.Name]; dup {
			return fmt.Errorf("tool %s is registered twice", d.Name)
		}
		next[d.Name] = d
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.defs = next
	return nil
}

func (r *Registry) Get(name string) (Def, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.defs[name]
	return d, ok
}

func (r *Registry) Snapshot() []Def {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Def, 0, len(r.defs))
	for _, d := range r.defs {
		out = append(out, d)
	}
	return out
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.defs))
	for n := range r.defs {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// SchemaRefiner 由工具入参结构体实现, 用于在推断出的 JSON Schema 上补充枚举与范围等约束 (由 loop 执行前统一校验).
type SchemaRefiner interface {
	RefineSchema(s *jsonschema.Schema)
}

// schemaOf 由 Go 结构体推断 JSON Schema: 去除切片/指针附带的 null 类型, ID 映射为 string, 并调用 SchemaRefiner.
func schemaOf[T any]() json.RawMessage {
	s, err := jsonschema.For[T](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{reflect.TypeFor[ID](): {Type: "string"}}})
	if err != nil {
		panic(fmt.Sprintf("tool: infer the schema of %T: %v", *new(T), err))
	}
	withoutNull(s)
	if r, ok := any(new(T)).(SchemaRefiner); ok {
		r.RefineSchema(s)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return raw
}

func withoutNull(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	if types := slices.DeleteFunc(slices.Clone(s.Types), func(t string) bool { return t == "null" }); len(types) != len(s.Types) {
		s.Types = types
		if len(types) == 1 {
			s.Type, s.Types = types[0], nil
		}
	}
	for _, p := range s.Properties {
		withoutNull(p)
	}
	withoutNull(s.Items)
	withoutNull(s.AdditionalProperties)
}

// Typed 从入参结构体 T 自动推断 Schema 并包装 JSON 解码, 供内置工具使用.
func Typed[T any](d Def, fn func(ctx context.Context, env Env, in T) Result) Def {
	d.Schema = schemaOf[T]()
	d.Call = func(ctx context.Context, env Env, raw json.RawMessage) Result {
		var in T
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return Errorf("Invalid input: %v", err)
			}
		}
		return fn(ctx, env, in)
	}
	return d
}

// ID 为工具入参中的正整数标识符, JSON 编码为十进制字符串 (支持前导 #).
type ID int64

func (id *ID) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("an id is a string such as \"42\", got %s", b)
	}
	n, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(s), "#"), 10, 64)
	if err != nil || n <= 0 {
		return fmt.Errorf("invalid id %q", s)
	}
	*id = ID(n)
	return nil
}

func (id ID) MarshalJSON() ([]byte, error) { return json.Marshal(strconv.FormatInt(int64(id), 10)) }
