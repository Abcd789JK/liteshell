package app

import (
	"archive/tar"
	"context"
	"errors"
	"testing"
	"time"
)

func TestCheckArchiveRejectsSpecialBits(t *testing.T) {
	for _, mode := range []int64{0o4755, 0o2755, 0o1755} {
		p := makeArchive(t, []tar.Header{{Name: "app", Typeflag: tar.TypeReg, Mode: mode, Uid: 0, Gid: 0}})
		if err := checkArchiveEntries(p); err == nil {
			t.Fatalf("mode %04o 应被拒绝", mode)
		}
	}
}

func TestTargetGateNestedConflictAndCancel(t *testing.T) {
	g := newTargetGate()
	release, err := g.acquire(context.Background(), "up:/root/proj")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		r, err := g.acquire(context.Background(), "up:/root/proj/sub/file")
		if err == nil {
			r()
		}
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("嵌套目标没被目标门挡住")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.acquire(ctx, "up:/x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消不应拿到目标门，got %v", err)
	}
}
