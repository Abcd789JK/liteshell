package main

import (
	"context"
	"testing"
	"time"
)

// 同一本地目标的传输在队列层串行：第二个等第一个释放才放行，
// 不同目标不互等，等待中取消直接退出。
func TestTargetGateSerializes(t *testing.T) {
	g := newTargetGate()
	release1, err := g.acquire(context.Background(), `C:\Users\a\Desktop\LiteShell\mihomo`)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := g.acquire(ctx, "c:/users/a/desktop/liteshell/mihomo"); err == nil {
		t.Error("同目标不同写法第二个应等待到超时")
	}
	releaseOther, err := g.acquire(context.Background(), `C:\Users\a\Desktop\LiteShell\other`)
	if err != nil {
		t.Fatal(err)
	}
	releaseOther()
	release1()
	release2, err := g.acquire(context.Background(), `C:\Users\a\Desktop\LiteShell\mihomo`)
	if err != nil {
		t.Fatal(err)
	}
	release2()
}
