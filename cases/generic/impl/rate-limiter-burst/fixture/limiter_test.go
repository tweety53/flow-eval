package ratelimiter

import (
	"testing"
	"time"
)

func TestAllowBasic(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := New(1, 2, t0)
	if !l.Allow(t0) || !l.Allow(t0) {
		t.Fatal("expected initial burst of 2 to pass")
	}
	if l.Allow(t0) {
		t.Fatal("expected 3rd call at t0 to be rejected")
	}
}
