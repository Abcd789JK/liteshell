package files

import (
	"context"
	"testing"
)

func TestChmodRecursiveProtectedRejected(t *testing.T) {
	c := &Client{}
	if _, err := c.ChmodRecursiveCtx(context.Background(), "/", 0o755); err == nil {
		t.Fatal("根目录递归 chmod 应拒绝")
	}
	if _, err := c.ChmodRecursiveCtx(context.Background(), "/etc", 0o755); err == nil {
		t.Fatal("/etc 递归 chmod 应拒绝")
	}
}

func TestPermOrDefaultNotWorldReadable(t *testing.T) {
	if got := permOrDefault(0); got != 0o600 {
		t.Fatalf("permOrDefault(0)=%o want 600", got)
	}
}
