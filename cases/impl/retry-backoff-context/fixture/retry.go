package retry

import (
	"context"
	"time"
)

// Do calls fn up to maxAttempts times with exponential backoff starting at baseDelay.
func Do(ctx context.Context, maxAttempts int, baseDelay time.Duration, isRetryable func(error) bool, fn func(context.Context) error) error {
	var err error
	delay := baseDelay
	for i := 0; i < maxAttempts; i++ {
		err = fn(ctx)
		if err == nil {
			return nil
		}
		if i < maxAttempts-1 {
			time.Sleep(delay)
			delay *= 2
		}
	}
	return err
}
