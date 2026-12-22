package ratelimiter

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeldoutBurstCap(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := New(10, 3, t0)
	// Advance 10 seconds: 100 tokens would accrue if uncapped, must cap at burst=3.
	t1 := t0.Add(10 * time.Second)
	for i := range 3 {
		if !l.Allow(t1) {
			t.Fatalf("call %d at t1 should be allowed", i+1)
		}
	}
	if l.Allow(t1) {
		t.Fatal("4th call at t1 should be rejected (burst cap is 3)")
	}
}

func TestHeldoutClockBackwards(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC)
	l := New(10, 2, t0)
	// Earlier timestamp must not drain tokens.
	if !l.Allow(t0.Add(-5 * time.Second)) {
		t.Fatal("expected Allow with earlier timestamp to succeed while tokens remain")
	}
	if !l.Allow(t0) {
		t.Fatal("expected second token to still be available")
	}
}

func TestHeldoutConcurrentRace(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := New(0, 50, t0)
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow(t0) {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != 50 {
		t.Fatalf("allowed = %d, want 50", got)
	}
}
