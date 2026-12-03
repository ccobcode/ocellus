package backoff

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDelayDoublesUpToMax(t *testing.T) {
	p := Policy{Initial: 250 * time.Millisecond, Max: time.Second}
	for i, want := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, time.Second} {
		if got := p.Delay(i); got != want {
			t.Errorf("Delay(%d) = %v, want %v", i, got, want)
		}
	}
}

func TestDoRetriesUntilSuccessOrLimit(t *testing.T) {
	p := Policy{Initial: time.Millisecond, Max: time.Millisecond, Attempts: 3}
	calls := 0
	err := Do(context.Background(), p, func(int) error { calls++; return errors.New("boom") })
	if err == nil || calls != 3 {
		t.Fatalf("limit: calls=%d err=%v", calls, err)
	}
	calls = 0
	err = Do(context.Background(), Policy{Initial: time.Millisecond, Max: time.Millisecond}, func(attempt int) error {
		calls++
		if attempt < 2 {
			return errors.New("not yet")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("success: calls=%d err=%v", calls, err)
	}
}

func TestDoStopsOnPermanentAndContext(t *testing.T) {
	want := errors.New("bad input")
	calls := 0
	err := Do(context.Background(), Policy{Initial: time.Millisecond, Max: time.Millisecond}, func(int) error { calls++; return Permanent(want) })
	if err != want || calls != 1 {
		t.Fatalf("permanent: calls=%d err=%v", calls, err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	stop := errors.New("closing")
	cancel(stop)
	err = Do(ctx, Policy{Initial: time.Hour, Max: time.Hour}, func(int) error { return errors.New("x") })
	if err != stop {
		t.Fatalf("context: %v", err)
	}
}
