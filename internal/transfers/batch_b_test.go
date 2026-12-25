package transfers

import (
	"context"
	"errors"
	"testing"
)

func TestQueueCancelledBeforeAdmissionDoesNotRun(t *testing.T) {
	q := NewQueue(func() int { return 1 })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	err := q.RunContext(ctx, func() error { ran = true; return nil })
	if ran || !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消任务不应运行，ran=%v err=%v", ran, err)
	}
}
