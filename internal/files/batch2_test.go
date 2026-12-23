package files

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// S3: 净化后完全同名也冲突。
func TestCheckCollisionsExactSame(t *testing.T) {
	items := []string{"/tmp/a_b", "/tmp/a_b"}
	if err := checkCollisions(items, func(s string) string { return s }); err == nil {
		t.Fatal("完全同名应报冲突")
	}
}

// S9: Join 不能逃出目录。
func TestJoinCannotEscape(t *testing.T) {
	for _, name := range []string{"../etc", "..", ".", "a/b", "/etc/passwd"} {
		got := Join("/root/dir", name)
		if !strings.HasPrefix(got, "/root/dir/") {
			t.Errorf("Join(%q)=%q 逃出目录", name, got)
		}
	}
	if got := Join("/root/dir", "a.txt"); got != "/root/dir/a.txt" {
		t.Errorf("正常 Join=%q", got)
	}
}

// S2/S6: meta 不存明文源路径，身份不同不匹配，旧 meta 不匹配。
func TestPartMetaIdentityAndHash(t *testing.T) {
	info := fakeInfo{size: 10, mod: time.Unix(1, 0)}
	m := metaFor("/home/user/secret.txt", info)
	m.Identity = "id-a"
	if strings.Contains(m.Source, "secret") || strings.Contains(m.Source, "/home") {
		t.Fatalf("meta Source 泄露路径 %q", m.Source)
	}
	if !m.matchesIdentity("/home/user/secret.txt", info, "id-a") {
		t.Fatal("同身份应匹配")
	}
	if m.matchesIdentity("/home/user/secret.txt", info, "id-b") {
		t.Fatal("跨服务器身份不应匹配")
	}
	old := partMeta{Source: "/f.bin", Size: 10, Mod: info.mod.UnixNano()}
	if old.matchesIdentity("/f.bin", info, "id-a") {
		t.Fatal("旧 meta 无身份不应匹配")
	}
}

type fakeInfo struct {
	size int64
	mod  time.Time
}

func (f fakeInfo) Name() string       { return "f" }
func (f fakeInfo) Size() int64        { return f.size }
func (f fakeInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeInfo) ModTime() time.Time { return f.mod }
func (f fakeInfo) IsDir() bool        { return false }
func (f fakeInfo) Sys() any           { return nil }

// S4: 上传 FIFO 在 Open 前拒绝（不阻塞）。
func TestUploadRejectsFIFO(t *testing.T) {
	c := memClient(t)
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := exec.Command("mkfifo", fifo).Run(); err != nil {
		t.Skipf("建不了 FIFO: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.UploadCtx(ctx, fifo, "/pipe", nil, nil); err == nil {
		t.Fatal("FIFO 上传应拒绝")
	}
}

// S4: 下载特殊文件拒绝；编辑器 ReadFile 拒绝目录/特殊。
func TestDownloadAndReadRejectNonRegular(t *testing.T) {
	c := fsClient(t)
	local := filepath.Join(t.TempDir(), "zero")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.DownloadCtx(ctx, "/dev/zero", local, nil, nil); err == nil {
		t.Fatal("/dev/zero 下载应拒绝")
	}
	if _, err := c.ReadFile("/dev/null", 1024); err == nil {
		t.Fatal("ReadFile 特殊文件应拒绝")
	}
}

// S5: renameReplace 备份删除失败要报错告知位置；备份名随机预检。
func TestRenameReplaceBackupRemoveFailure(t *testing.T) {
	r := &fakeRenamer{posixErr: os.ErrInvalid, removeErr: os.ErrPermission}
	err := renameReplace(r, "/tmp/new.part", "/tmp/dst", true)
	if err == nil || !strings.Contains(err.Error(), ".bak") {
		t.Fatalf("备份删不掉应报错告知位置，得 %v", err)
	}
	if len(r.renamed) > 0 && r.renamed[0] == "/tmp/dst->/tmp/new.part.bak" {
		t.Fatal("备份名应随机后缀")
	}
}

// S14: ExistsErr 断链算存在（Lstat）。
func TestExistsErrBrokenSymlink(t *testing.T) {
	c := fsClient(t)
	dir := t.TempDir()
	link := filepath.Join(dir, "broken")
	if err := os.Symlink(filepath.Join(dir, "nope"), link); err != nil {
		t.Skip(err)
	}
	ok, err := c.ExistsErr(link)
	if err != nil || !ok {
		t.Fatalf("断链应存在 ok=%v err=%v", ok, err)
	}
}

// S15: WriteFile 链接环不无限递归。
func TestWriteFileSymlinkLoop(t *testing.T) {
	c := fsClient(t)
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	os.Symlink(b, a)
	os.Symlink(a, b)
	done := make(chan error, 1)
	go func() { done <- c.WriteFile(a, []byte("x")) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("链接环应报错")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("链接环无限递归")
	}
}

// S19: copyCtx 停滞超时。
func TestCopyCtxStallTimeout(t *testing.T) {
	old := stallTimeout
	stallTimeout = 100 * time.Millisecond
	defer func() { stallTimeout = old }()
	src := &blockingReader{closed: make(chan struct{})}
	var dst strings.Builder
	done := make(chan error, 1)
	go func() { done <- copyCtx(context.Background(), &dst, src, 0, 10, nil) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("停滞应失败")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("停滞未超时")
	}
}
