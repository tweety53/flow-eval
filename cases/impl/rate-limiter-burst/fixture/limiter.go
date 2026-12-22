package ratelimiter

import "time"

// Limiter is a simple token-bucket rate limiter.
type Limiter struct {
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
}

// New creates a Limiter starting full at burst tokens.
func New(ratePerSec float64, burst int, start time.Time) *Limiter {
	return &Limiter{
		rate:   ratePerSec,
		burst:  float64(burst),
		tokens: float64(burst),
		last:   start,
	}
}

// Allow consumes one token if available at time now.
func (l *Limiter) Allow(now time.Time) bool {
	elapsed := now.Sub(l.last).Seconds()
	l.tokens += elapsed * l.rate
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}
