Fix the bugs in `retry.go`:

1. Respect `ctx` before starting each attempt and while sleeping between retries (return `ctx.Err()` promptly without waiting out the full backoff).
2. If `isRetryable` is non-nil and `isRetryable(err)` returns `false`, stop immediately and return `err` without further attempts.
3. If `maxAttempts <= 0`, treat it as 1 attempt.
4. Keep the signature of `Do` unchanged and add unit tests covering context cancellation during backoff and non-retryable errors.
