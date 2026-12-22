package loop

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// 重启补的结果追加在已有消息的末尾, 落在附着的文字后面: 发出去时结果排回最前, 各自保持原来的顺序.
func TestToolResultsGoBeforeTextInTheSameUserMessage(t *testing.T) {
	out := pairToolResults([]Message{
		{Role: "assistant", Parts: []Part{
			{Type: "tool_call", ToolUseID: "a", Input: json.RawMessage(`{}`)},
			{Type: "tool_call", ToolUseID: "b", Input: json.RawMessage(`{}`)},
		}},
		{Role: "user", Parts: []Part{
			{Type: "tool_result", ToolUseID: "a"},
			{Type: "text", Text: "attached", ToolUseID: "a"},
			{Type: "text", Text: "context"},
			{Type: "tool_result", ToolUseID: "b"},
		}},
	})
	var got []string
	for _, p := range out[1].Parts {
		got = append(got, p.Type+":"+p.ToolUseID+p.Text)
	}
	if s := strings.Join(got, ","); s != "tool_result:a,tool_result:b,text:aattached,text:context" {
		t.Fatalf("parts = %s", s)
	}
}

// 交给模型的图片与 PDF 在请求时才读出; 画像不接受图片或 PDF 时换成说明 (PDF 的用调用方给的), 读不到的换成说明.
func TestAttachMedia(t *testing.T) {
	msgs := []Message{
		{Role: "user", Parts: []Part{{Type: "media", Media: []Media{
			{Path: "a.png", MediaType: "image/png"},
			{Path: "b.pdf", MediaType: "application/pdf"},
			{Path: "missing.png", MediaType: "image/png"},
		}}}},
	}
	reads := 0
	load := func(m Media) ([]byte, error) {
		reads++
		if m.Path == "missing.png" {
			return nil, errors.New("不存在")
		}
		return []byte("x"), nil
	}
	l := &loop{spec: Spec{Profile: Profile{Format: "openai", Images: true}, LoadMedia: load, MediaNotes: MediaNotes{PDFUnsupported: "use pdftotext"}}}
	got := l.attachMedia(cloneMessages(msgs))[0].Parts[0].Media
	if string(got[0].Data) != "x" || got[1].Note != "use pdftotext" || got[2].Note == "" {
		t.Fatalf("图片附上, PDF 换成调用方给的说明, 读不到的换成说明: %+v", got)
	}
	l.attachMedia(cloneMessages(msgs))
	if reads != 3 {
		t.Fatalf("同一份内容这一轮只读一次: %d", reads)
	}
	if msgs[0].Parts[0].Media[0].Data != nil {
		t.Fatal("不改历史本身")
	}
	l = &loop{spec: Spec{Profile: Profile{Format: "anthropic"}, LoadMedia: load}}
	if got := l.attachMedia(cloneMessages(msgs))[0].Parts[0].Media; got[0].Data != nil || got[0].Note == "" {
		t.Fatalf("模型不支持图片时换成说明: %+v", got)
	}
}

// 模型给的工具参数不是合法 JSON (数组后面跟了中文): 换成 {} 才能落库, 理由里带原文, 合法的不动.
func TestRejectInvalidToolInput(t *testing.T) {
	parts := []Part{
		{Type: "tool_call", ToolUseID: "bad", Input: json.RawMessage(`{"ids":["a"]说明}`)},
		{Type: "tool_call", ToolUseID: "ok", Input: json.RawMessage(`{"ids":["a"]}`)},
	}
	bad := rejectInvalidInput(parts)
	if _, err := json.Marshal(parts); err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(parts[0].Input) != `{}` || string(parts[1].Input) != `{"ids":["a"]}` {
		t.Fatalf("inputs = %s, %s", parts[0].Input, parts[1].Input)
	}
	if len(bad) != 1 || !strings.Contains(bad["bad"], `["a"]说明`) {
		t.Fatalf("bad = %v", bad)
	}
}

// 模型给的参数有重复键 (Go 与 JSON.parse 都取后者, 严格的上游却整条请求拒收): 落库前合并, 已落库的回放时合并, 嵌套的也合并,
// 大整数与 <>& 不走样, 数组里的兄弟对象各算各的; 没有重复键的一个字节不动 (提示缓存), 历史本身不改.
func TestDuplicateKeysInToolInputKeepTheLastValue(t *testing.T) {
	dup := `{"basis_refs":["l1"],"note":"a<b&c","n":12345678901234567890,"meta":{"k":1,"k":2},"basis_refs":["l2"]}`
	want := `{"basis_refs":["l2"],"meta":{"k":2},"n":12345678901234567890,"note":"a<b&c"}`
	clean := `{ "z": 1, "a": [ {"k": 1}, {"k": 2} ] }`
	parts := []Part{
		{Type: "tool_call", ToolUseID: "dup", Input: json.RawMessage(dup)},
		{Type: "tool_call", ToolUseID: "clean", Input: json.RawMessage(clean)},
	}
	if bad := rejectInvalidInput(parts); len(bad) != 0 {
		t.Fatalf("bad = %v", bad)
	}
	if string(parts[0].Input) != want || string(parts[1].Input) != clean {
		t.Fatalf("inputs = %s, %s", parts[0].Input, parts[1].Input)
	}
	hist := []Message{{Role: "assistant", Parts: []Part{{Type: "tool_call", ToolUseID: "x", Input: json.RawMessage(dup)}}}}
	if got := forModel(hist, Profile{Model: "A"})[0].Parts[0].Input; string(got) != want {
		t.Fatalf("replayed = %s", got)
	}
	if string(hist[0].Parts[0].Input) != dup {
		t.Fatal("不改历史本身")
	}
}

// 历史按目标模型写: 出自同一个模型的助手消息原样 (思考块, redacted_thinking, 供应商的 id), 别的模型的去掉思考, 调用用 Ocellus 的 id;
// 结果与附着的文字跟着调用的 id. A→B→A 来回换, 发给 A 的两次完全相同, 后来追加的消息不改变前面的 (前缀不变).
func TestHistoryIsWrittenForTheTargetModel(t *testing.T) {
	hist := []Message{
		{Role: "user", Parts: []Part{{Type: "text", Text: "go"}}},
		{Role: "assistant", Meta: &MessageMeta{Model: "A"}, Parts: []Part{
			{Type: "thinking", Text: "ta", Signature: "sa"}, {Type: "redacted_thinking", Data: "ra"},
			{Type: "tool_call", ToolUseID: "ocellus-1", ProviderID: "pa", Name: "Echo"},
		}},
		{Role: "user", Parts: []Part{{Type: "tool_result", ToolUseID: "ocellus-1", Output: "1"}, {Type: "text", Text: "att", ToolUseID: "ocellus-1"}}},
		{Role: "assistant", Meta: &MessageMeta{Model: "B"}, Parts: []Part{
			{Type: "thinking", Text: "tb", Signature: "sb"}, {Type: "tool_call", ToolUseID: "ocellus-2", ProviderID: "pb", Name: "Echo"},
		}},
		{Role: "user", Parts: []Part{{Type: "tool_result", ToolUseID: "ocellus-2", Output: "2"}}},
	}
	brief := func(msgs []Message) string {
		var out []string
		for _, m := range msgs {
			for _, p := range m.Parts {
				out = append(out, p.Type+":"+p.ToolUseID+p.ProviderID+p.Signature+p.Data)
			}
		}
		return strings.Join(out, " ")
	}
	forA, forB := brief(forModel(hist, Profile{Model: "A"})), brief(forModel(hist, Profile{Model: "B"}))
	if want := "text: thinking:sa redacted_thinking:ra tool_call:pa tool_result:pa text:pa tool_call:ocellus-2 tool_result:ocellus-2"; forA != want {
		t.Fatalf("发给 A:\n%s\nwant\n%s", forA, want)
	}
	if want := "text: tool_call:ocellus-1 tool_result:ocellus-1 text:ocellus-1 thinking:sb tool_call:pb tool_result:pb"; forB != want {
		t.Fatalf("发给 B:\n%s\nwant\n%s", forB, want)
	}
	again, _ := json.Marshal(forModel(hist, Profile{Model: "A"}))
	first, _ := json.Marshal(forModel(hist, Profile{Model: "A"}))
	prefix, _ := json.Marshal(forModel(hist[:3], Profile{Model: "A"}))
	whole, _ := json.Marshal(forModel(hist, Profile{Model: "A"})[:3])
	if string(again) != string(first) || string(prefix) != string(whole) {
		t.Fatalf("同一个目标每次相同, 追加消息不改前面的:\n%s\n%s", prefix, whole)
	}
	if hist[1].Parts[2].ToolUseID != "ocellus-1" || len(hist[3].Parts) != 2 {
		t.Fatal("不改历史本身")
	}
}

// 图片与 PDF 的预算从最早的往后分配: 第 21 份到来时前 20 份照旧附上 (发出去的前面不变), 第 21 份换成说明; 字节超出的同样换成说明.
func TestMediaBudgetIsAllocatedFromTheOldest(t *testing.T) {
	var msgs []Message
	for i := range maxMediaPerRequest + 1 {
		msgs = append(msgs, Message{Role: "user", Parts: []Part{{Type: "media", Media: []Media{{Path: fmt.Sprintf("%02d.png", i), MediaType: "image/png"}}}}})
	}
	load := func(m Media) ([]byte, error) { return []byte(m.Path), nil }
	l := &loop{spec: Spec{Profile: Profile{Images: true}, LoadMedia: load}}
	sent := func(msgs []Message) string { // 发出去的样子: 每份的路径, 内容与说明
		var b strings.Builder
		for _, m := range msgs {
			for _, md := range m.Parts[0].Media {
				fmt.Fprintf(&b, "%s=%s|%s;", md.Path, md.Data, md.Note)
			}
		}
		return b.String()
	}
	before := sent(l.attachMedia(cloneMessages(msgs[:maxMediaPerRequest])))
	got := l.attachMedia(cloneMessages(msgs))
	after := sent(got[:maxMediaPerRequest])
	for i, m := range got {
		attached := m.Parts[0].Media[0].Data != nil
		if attached != (i < maxMediaPerRequest) {
			t.Fatalf("第 %d 份: %+v", i, m.Parts[0].Media[0])
		}
	}
	if before != after || got[maxMediaPerRequest].Parts[0].Media[0].Note != mediaFull {
		t.Fatalf("前 20 份不变, 第 21 份是说明: %+v", got[maxMediaPerRequest].Parts[0].Media[0])
	}

	big := func(Media) ([]byte, error) { return make([]byte, maxMediaBytes/2+1), nil }
	l = &loop{spec: Spec{Profile: Profile{Images: true}, LoadMedia: big}}
	got = l.attachMedia(cloneMessages(msgs[:3]))
	if got[0].Parts[0].Media[0].Data == nil || got[1].Parts[0].Media[0].Note != mediaFull || got[2].Parts[0].Media[0].Note != mediaFull {
		t.Fatalf("字节超出的换成说明: %+v", got)
	}
}
