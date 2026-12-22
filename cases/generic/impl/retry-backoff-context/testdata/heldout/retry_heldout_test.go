package retry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHeldoutCancelDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := Do(ctx, 3, 250*time.Millisecond, nil, func(context.Context) error {
		return errors.New("boom")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("took %v to cancel, expected prompt exit", elapsed)
	}
}

func TestHeldoutNonRetryableStopsImmediately(t *testing.T) {
	perm := errors.New("permanent")
	calls := 0
	err := Do(context.Background(), 5, time.Millisecond, func(e error) bool {
		return !errors.Is(e, perm)
	}, func(context.Context) error {
		calls++
		return perm
	})
	if !errors.Is(err, perm) || calls != 1 {
		t.Fatalf("err=%v calls=%d, want perm and 1 call", err, calls)
	}
}
