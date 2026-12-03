package sandbox

import (
	"context"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// 跑的命令可能改了文件: 结束时报一次; 在跑的期间有了输出又静下来 Quiet, 不等它结束先报一次.
func TestRunReportsChangesWhenItEndsAndWhenItGoesQuiet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("local commands need a POSIX shell")
	}
	var calls atomic.Int32
	b, err := New(Config{Mode: ModeLocal, Dir: t.TempDir(), Changed: func() { calls.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	if res := b.Run(context.Background(), Exec{Command: "true", Out: io.Discard}); res.Err != nil {
		t.Fatal(res.Err)
	}
	if calls.Load() != 1 {
		t.Fatalf("a finished command reports once: %d", calls.Load())
	}

	calls.Store(0)
	done := make(chan Result, 1)
	go func() { done <- b.Run(context.Background(), Exec{Command: "echo written; sleep 2", Out: io.Discard}) }()
	deadline := time.Now().Add(Quiet + 800*time.Millisecond)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("the command ended before the quiet report could be checked")
	default:
	}
	if calls.Load() != 1 {
		t.Fatalf("output that went quiet should report while the command runs: %d", calls.Load())
	}
	<-done
	if calls.Load() != 2 {
		t.Fatalf("and once more when it ends: %d", calls.Load())
	}
}
