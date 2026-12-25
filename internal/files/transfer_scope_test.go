package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// 独占通道传输后，父客户端目录缓存要失效，列表能看到新文件。
func TestUploadExclusiveInvalidatesParentCache(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	if err := c.Mkdir("/work"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.List("/work"); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(local, []byte("a"), 0o600)
	if err := c.UploadCtx(context.Background(), local, "/work/a.txt", nil, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := c.List("/work")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name == "a.txt" {
			found = true
		}
	}
	if !found {
		t.Fatal("上传后父客户端缓存没失效，列表看不到新文件")
	}
}

// 独占通道下同目标并发上传仍串行，锁键不能按独占客户端指针算。
func TestConcurrentUploadSameTargetSerializesExclusive(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	data := strings.Repeat("x", 4<<20)
	local := filepath.Join(t.TempDir(), "big.bin")
	os.WriteFile(local, []byte(data), 0o600)
	releaseFirst := make(chan struct{})
	var firstOnce sync.Once
	firstProgress := func(done, total int64) {
		firstOnce.Do(func() { <-releaseFirst })
	}
	secondProgressed := make(chan struct{}, 1)
	secondProgress := func(done, total int64) {
		select {
		case secondProgressed <- struct{}{}:
		default:
		}
	}
	errs := make(chan error, 2)
	go func() { errs <- c.UploadCtx(context.Background(), local, "/big.bin", firstProgress, nil) }()
	time.Sleep(150 * time.Millisecond)
	go func() { errs <- c.UploadCtx(context.Background(), local, "/big.bin", secondProgress, nil) }()
	select {
	case <-secondProgressed:
		t.Fatal("第二个同目标上传在第一个完成前就开始了")
	case <-time.After(300 * time.Millisecond):
	}
	close(releaseFirst)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	back := filepath.Join(t.TempDir(), "back.bin")
	if err := c.DownloadCtx(context.Background(), "/big.bin", back, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(back)
	if string(got) != data {
		t.Fatal("最终文件不完整")
	}
}

// 前置阶段停滞也要自动中止，不只 copy 阶段。
func TestDownloadStallDuringStat(t *testing.T) {
	old := stallTimeout
	stallTimeout = 300 * time.Millisecond
	defer func() { stallTimeout = old }()
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	src := filepath.Join(t.TempDir(), "stage.bin")
	os.WriteFile(src, []byte("data"), 0o600)
	if err := c.UploadCtx(context.Background(), src, "/stage.bin", nil, nil); err != nil {
		t.Fatal(err)
	}
	b.listPath = "/stage.bin"
	b.listMethod = "Stat"
	b.blockList.Store(true)
	err := runWithGuard(t, "Stat 停滞下载", func() error {
		return c.DownloadCtx(context.Background(), "/stage.bin", filepath.Join(t.TempDir(), "stage.bin"), nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "停滞") {
		t.Fatalf("应报停滞，got %v", err)
	}
}

// rename 请求阻塞时取消：返回取消，目标保持旧内容。
func TestUploadCancelDuringRename(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	old := filepath.Join(t.TempDir(), "old.bin")
	os.WriteFile(old, []byte("old"), 0o600)
	if err := c.UploadCtx(context.Background(), old, "/f.bin", nil, nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "new.bin")
	os.WriteFile(local, []byte("new"), 0o600)
	b.cmdPath = "/f.bin.part"
	b.cmdMethod = "Rename"
	b.blockCmd.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.UploadCtx(ctx, local, "/f.bin", nil, nil) }()
	waitEntered(t, b, "cmd ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断 rename 阶段")
	}
	b.blockCmd.Store(false)
	b.unblock()
	back := filepath.Join(t.TempDir(), "back.bin")
	if err := c.DownloadCtx(context.Background(), "/f.bin", back, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(back)
	if string(got) != "old" {
		t.Fatalf("rename 取消后目标被覆盖了：%q", got)
	}
}

// 下载 copy 完成、rename 前取消：本地旧文件保留。
func TestDownloadCancelBeforeRenameKeepsTarget(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	src := filepath.Join(t.TempDir(), "new.bin")
	os.WriteFile(src, []byte(strings.Repeat("n", 100000)), 0o600)
	if err := c.UploadCtx(context.Background(), src, "/f.bin", nil, nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(local, []byte("old"), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	err := c.DownloadCtx(ctx, "/f.bin", local, func(done, total int64) {
		if done == total {
			cancel()
		}
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("rename 前取消应返回 context.Canceled，got %v", err)
	}
	got, _ := os.ReadFile(local)
	if string(got) != "old" {
		t.Fatalf("取消后本地目标被覆盖了：%q", got)
	}
}
