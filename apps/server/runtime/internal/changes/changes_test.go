package changes

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func next(t *testing.T, ch <-chan Frame) Frame {
	t.Helper()
	select {
	case f := <-ch:
		return f
	case <-time.After(2 * time.Second):
		t.Fatal("no frame")
		return Frame{}
	}
}

// 订阅先收到一帧 reset; 合并窗口里同一个对象的事实合成一条, What 取并集, 对象按先到的次序.
func TestFactsInAWindowAreMergedPerObject(t *testing.T) {
	h := New()
	ch, stop := h.Subscribe()
	defer stop()
	if f := next(t, ch); !f.Reset {
		t.Fatalf("first frame should be a reset: %+v", f)
	}
	h.Publish(Fact{Topic: TopicSession, ID: 7, What: []string{"row"}})
	h.Publish(Fact{Topic: TopicPlugin, Plugin: "motive", Workspace: 1})
	h.Publish(Fact{Topic: TopicSession, ID: 7, What: []string{"round", "row"}})
	h.Publish(Fact{Topic: TopicSession, ID: 8, What: []string{"row"}})
	want := []Fact{
		{Topic: TopicSession, ID: 7, What: []string{"round", "row"}},
		{Topic: TopicPlugin, Plugin: "motive", Workspace: 1},
		{Topic: TopicSession, ID: 8, What: []string{"row"}},
	}
	if f := next(t, ch); f.Reset || !reflect.DeepEqual(f.Facts, want) {
		t.Fatalf("merged frame: %+v", f)
	}
}

// 不带 what 的事实是 "这个对象的一切都可能变了": 窗口里它与带 what 的同一对象合并时, 合成的仍不带 what (不论先后).
func TestAFactWithoutWhatMergesIntoEverything(t *testing.T) {
	h := New()
	ch, stop := h.Subscribe()
	defer stop()
	next(t, ch)
	h.Publish(Fact{Topic: TopicPlugin, Plugin: "ocellus", Workspace: 3, What: []string{"credential"}})
	h.Publish(Fact{Topic: TopicPlugin, Plugin: "ocellus", Workspace: 3})
	h.Publish(Fact{Topic: TopicPlugin, Plugin: "ocellus", Workspace: 3, What: []string{"host"}})
	h.Publish(Fact{Topic: TopicSession, ID: 9})
	h.Publish(Fact{Topic: TopicSession, ID: 9, What: []string{"row"}})
	want := []Fact{
		{Topic: TopicPlugin, Plugin: "ocellus", Workspace: 3},
		{Topic: TopicSession, ID: 9},
	}
	if f := next(t, ch); f.Reset || !reflect.DeepEqual(f.Facts, want) {
		t.Fatalf("merged frame: %+v", f)
	}
}

// 订阅者没跟上 (通道满了) 时丢掉的事实不补, 腾出地方之后先给一帧 reset, 让它把正在显示的读数全部重取.
func TestALaggingSubscriberGetsAReset(t *testing.T) {
	h := New()
	ch, stop := h.Subscribe()
	defer stop()
	next(t, ch)
	for i := range cap(ch) + 2 {
		h.Publish(Fact{Topic: TopicSession, ID: int64(i)})
		h.flush()
	}
	for len(ch) > 0 {
		<-ch
	}
	h.Publish(Fact{Topic: TopicFiles, Workspace: 1})
	h.flush()
	if f := next(t, ch); !f.Reset {
		t.Fatalf("after lagging the next frame should be a reset: %+v", f)
	}
}

// 没跟上的订阅者腾出地方之后, 没有新的事实也收到欠着的 reset.
func TestALaggingSubscriberGetsItsResetWithoutANewFact(t *testing.T) {
	h := New()
	ch, stop := h.Subscribe()
	defer stop()
	for range cap(ch) {
		h.Publish(Fact{Topic: TopicFiles, Workspace: 1})
		h.flush()
	}
	for len(ch) > 0 {
		<-ch
	}
	if f := next(t, ch); !f.Reset {
		t.Fatalf("the owed frame should be a reset: %+v", f)
	}
}

// 没人订阅时不攒事实; nil 的 Hub 上 Publish 什么也不做.
func TestPublishWithoutSubscribersKeepsNothing(t *testing.T) {
	var nilHub *Hub
	nilHub.Publish(Fact{Topic: TopicFiles})
	h := New()
	h.Publish(Fact{Topic: TopicFiles, Workspace: 1})
	if len(h.pending) != 0 || h.timer != nil {
		t.Fatalf("facts kept without subscribers: %+v", h.pending)
	}
}

// 变更流是 SSE: 连上先收到 reset, 报了事实之后收到合并后的那一帧; Close 结束连接.
func TestServeHTTPStreamsFramesAsSSE(t *testing.T) {
	h := New()
	srv := httptest.NewServer(h)
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type: %q", ct)
	}
	lines := bufio.NewScanner(res.Body)
	data := func() string {
		for lines.Scan() {
			if after, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				return after
			}
		}
		t.Fatalf("stream ended: %v", lines.Err())
		return ""
	}
	if got := data(); got != `{"reset":true}` {
		t.Fatalf("first frame: %s", got)
	}
	h.Publish(Fact{Topic: TopicFiles, Workspace: 3})
	if got := data(); got != `{"facts":[{"topic":"files","workspace":3}]}` {
		t.Fatalf("fact frame: %s", got)
	}
	h.Close()
	if lines.Scan() && strings.HasPrefix(lines.Text(), "data: ") {
		t.Fatalf("stream should end after Close: %s", lines.Text())
	}
}
