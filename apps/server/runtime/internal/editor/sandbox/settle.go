package sandbox

import (
	"io"
	"sync"
	"time"
)

// settle 对持续输出做防抖合并, 静默 Quiet 后触发 fn.
type settle struct {
	mu    sync.Mutex
	timer *time.Timer
	fn    func()
}

func (s *settle) poke() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fn == nil {
		return
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(Quiet, s.fire)
		return
	}
	s.timer.Reset(Quiet)
}

func (s *settle) fire() {
	s.mu.Lock()
	fn := s.fn
	s.timer = nil
	s.mu.Unlock()
	fn()
}

type settlingWriter struct {
	w io.Writer
	s *settle
}

func (o settlingWriter) Write(p []byte) (int, error) {
	o.s.poke()
	return o.w.Write(p)
}

type settlingReader struct {
	io.ReadWriter
	s *settle
}

func (t settlingReader) Read(p []byte) (int, error) {
	n, err := t.ReadWriter.Read(p)
	if n > 0 {
		t.s.poke()
	}
	return n, err
}
