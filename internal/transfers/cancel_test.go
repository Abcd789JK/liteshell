package transfers

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 取消收尾：状态已取消，清空已完成带走它。
func TestFinishCancelled(t *testing.T) {
	r := New()
	id := r.Start(Download, "a.iso", "/tmp/a.iso", "/root/a.iso", 100)
	r.Progress(id, 40, 100)
	r.Finish(id, context.Canceled)
	rec := r.List()[0]
	if rec.Status != Cancelled {
		t.Fatalf("状态 = %v, want Cancelled", rec.Status)
	}
	if rec.Done != 40 {
		t.Errorf("已传应保留 40, got %d", rec.Done)
	}
	if r.FinishedCount() != 1 || len(r.ClearFinished()) != 1 {
		t.Error("已取消应可清空")
	}
}

// 排队中取消：不等槽直接退出，后续任务照常放行。
func TestQueueRunContextCancelWaiting(t *testing.T) {
	q := NewQueue(func() int { return 1 })
	block := make(chan struct{})
	started := make(chan struct{})
	go q.Run(func() error { close(started); <-block; return nil })
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- q.RunContext(ctx, func() error { return errors.New("不该运行") }) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排队取消没退出")
	}
	close(block)
	// 取消的票号不能堵住后续
	done := make(chan error, 1)
	go func() { done <- q.Run(func() error { return nil }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("后续任务被取消票号堵住")
	}
}

// 终态记录不被迟到 Progress/SetNote/Finish 改写；不可取消标记如实。
func TestTerminalRecordImmutable(t *testing.T) {
	r := New()
	id := r.StartQueued(Download, "a", "/tmp/a", "/a", 100)
	r.MarkRunning(id)
	r.Progress(id, 40, 100)
	r.Finish(id, context.Canceled)
	r.Progress(id, 100, 100)
	r.SetNote(id, "迟到提示")
	r.Finish(id, nil)
	rec := r.List()[0]
	if rec.Status != Cancelled || rec.Done != 40 || rec.Note != "" {
		t.Fatalf("终态被改写: %+v", rec)
	}
	if !rec.Cancellable {
		t.Fatal("排队传输应可取消")
	}
	id2 := r.StartUncancellable(Upload, "edit", "内置编辑器", "/x", 3)
	_ = id2
	if r.List()[0].Cancellable {
		t.Fatal("不可取消传输不应标可取消")
	}
}
