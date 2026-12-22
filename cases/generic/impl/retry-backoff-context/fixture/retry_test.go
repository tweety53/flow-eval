package retry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetrySucceeds(t *testing.T) {
	calls := 0
	err := Do(context.Background(), 3, time.Millisecond, nil, func(context.Context) error {
		calls++
		if calls < 2 {
			return errors.New("temp")
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
