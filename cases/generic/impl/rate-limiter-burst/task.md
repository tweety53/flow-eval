Fix the bugs in `limiter.go`:

1. `Allow(now time.Time)` is called concurrently from multiple goroutines and must be race-free (`go test -race`).
2. Refilled tokens must never exceed `burst` (even after a long idle period).
3. If `now` is earlier than the previous timestamp (clock skew), do not subtract tokens or move `last` backwards.
4. Keep the exported API (`New`, `Allow`) unchanged and add unit tests covering these cases.
