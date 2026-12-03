package deadline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunReturnsWhatFnReturnsInTime(t *testing.T) {
	want := errors.New("boom")
	v, err := Run(context.Background(), func() (int, error) { return 7, want }, nil)
	if v != 7 || err != want {
		t.Fatalf("got %d %v", v, err)
	}
}

// 晚到的返回交给 late; Run 在 wait 结束时就返回 ErrExpired, 并带着 wait 的结束原因.
func TestALateReturnGoesToLate(t *testing.T) {
	wait, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	release := make(chan struct{})
	got := make(chan int, 1)
	v, err := Run(wait, func() (int, error) {
		<-release
		return 3, nil
	}, func(v int, err error) { got <- v })
	if v != 0 || !errors.Is(err, ErrExpired) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %d %v", v, err)
	}
	close(release)
	select {
	case v := <-got:
		if v != 3 {
			t.Fatalf("late got %d", v)
		}
	case <-time.After(time.Second):
		t.Fatal("late was not called")
	}
}

func TestAPanicBecomesAnError(t *testing.T) {
	_, err := Run(context.Background(), func() (string, error) { panic("kaboom") }, nil)
	if err == nil || errors.Is(err, ErrExpired) || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("got %v", err)
	}
}

// 返回与截止同时就绪: 取返回值. readyCtx 的 Done 等 fn 返回之后才交出已关闭的通道, 两边都就绪时 Run 才开始挑.
func TestAReturnReadyWithTheDeadlineWins(t *testing.T) {
	for range 100 {
		returned := make(chan struct{})
		v, err := Run(readyCtx{returned}, func() (int, error) {
			defer close(returned)
			return 1, nil
		}, nil)
		if v != 1 || err != nil {
			t.Fatalf("got %d %v", v, err)
		}
	}
}

type readyCtx struct{ returned chan struct{} }

func (readyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c readyCtx) Done() <-chan struct{} {
	<-c.returned
	time.Sleep(time.Millisecond) // fn 的结果在它返回之后才送出
	return closed
}
func (readyCtx) Err() error    { return context.Canceled }
func (readyCtx) Value(any) any { return nil }

var closed = func() chan struct{} { c := make(chan struct{}); close(c); return c }()
