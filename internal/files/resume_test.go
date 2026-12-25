package files

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// fsClient 真实文件系统 SFTP server（内存 handler 权限固定，验不了 chmod）。
func fsClient(t *testing.T) *Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	t.Cleanup(func() { server.Close() })
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	t.Cleanup(func() { c.Close() })
	return c
}

func memClient(t *testing.T) *Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	t.Cleanup(func() { server.Close() })
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	t.Cleanup(func() { c.Close() })
	return c
}

// 下载续传：本地已有 .part 前半段，只补后半段，完成后改名且 .part 消失。
func TestDownloadResumePart(t *testing.T) {
	c := memClient(t)
	data := []byte(strings.Repeat("abcdefgh", 1000))
	src := filepath.Join(t.TempDir(), "src.bin")
	os.WriteFile(src, data, 0o600)
	if err := c.Upload(src, "/f.bin", nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(local+".part", data[:3000], 0o600)
	e, err := c.Stat("/f.bin")
	if err != nil {
		t.Fatal(err)
	}
	c.SetIdentity("test-server")
	m := metaFor("/f.bin", fakeInfo{size: int64(len(data)), mod: e.ModTime})
	m.Identity = c.identity
	writeLocalMeta(local+".part", m)
	var first int64 = -1
	err = c.DownloadCtx(context.Background(), "/f.bin", local, func(done, total int64) {
		if first < 0 {
			first = done
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first < 3000 {
		t.Errorf("进度应从续传偏移起，首报 %d", first)
	}
	got, _ := os.ReadFile(local)
	if string(got) != string(data) {
		t.Error("续传结果内容不对")
	}
	if _, err := os.Stat(local + ".part"); !os.IsNotExist(err) {
		t.Error("完成后 .part 应改名消失")
	}
}

// 上传续传：远程已有 .part，补齐后改名。
func TestUploadResumePart(t *testing.T) {
	c := memClient(t)
	data := []byte(strings.Repeat("12345678", 1000))
	local := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(local, data, 0o600)
	// 先传前半段当 .part（本地 mtime 设旧，避免误判文件已变化）
	old := time.Now().Add(-time.Hour)
	os.Chtimes(local, old, old)
	part := filepath.Join(t.TempDir(), "part.bin")
	os.WriteFile(part, data[:4000], 0o600)
	if err := c.Upload(part, "/f.bin.part", nil); err != nil {
		t.Fatal(err)
	}
	c.SetIdentity("test-server")
	if info, err := os.Stat(local); err == nil {
		m := metaFor(local, info)
		m.Identity = c.identity
		c.writeRemoteMeta("/f.bin.part", m)
	}
	if err := c.UploadCtx(context.Background(), local, "/f.bin", nil, nil); err != nil {
		t.Fatal(err)
	}
	back := filepath.Join(t.TempDir(), "back.bin")
	if err := c.Download("/f.bin", back, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(back)
	if string(got) != string(data) {
		t.Error("上传续传内容不对")
	}
	if c.Exists("/f.bin.part") {
		t.Error("远程 .part 应改名消失")
	}
}

// 远程文件在 .part 之后变过：从头传并提示。
func TestDownloadRestartWhenRemoteChanged(t *testing.T) {
	c := memClient(t)
	local := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(local+".part", []byte("旧的旧的旧的"), 0o600)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(local+".part", old, old)
	data := []byte(strings.Repeat("new!", 500))
	src := filepath.Join(t.TempDir(), "src.bin")
	os.WriteFile(src, data, 0o600)
	if err := c.Upload(src, "/f.bin", nil); err != nil {
		t.Fatal(err)
	}
	var note string
	err := c.DownloadCtx(context.Background(), "/f.bin", local, nil, func(s string) { note = s })
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(local)
	if string(got) != string(data) {
		t.Error("变化后应从头传，结果内容不对")
	}
	if !strings.Contains(note, "从头") {
		t.Errorf("应提示从头传，note=%q", note)
	}
}

// 取消中途：返回 context.Canceled，.part 保留可续传，目标文件不出现。
func TestDownloadCancelKeepsPart(t *testing.T) {
	c := memClient(t)
	data := make([]byte, 2<<20)
	for i := range data {
		data[i] = byte(i)
	}
	src := filepath.Join(t.TempDir(), "src.bin")
	os.WriteFile(src, data, 0o600)
	if err := c.Upload(src, "/big.bin", nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "big.bin")
	ctx, cancel := context.WithCancel(context.Background())
	err := c.DownloadCtx(ctx, "/big.bin", local, func(done, total int64) {
		if done > 0 {
			cancel()
		}
	}, nil)
	if err == nil {
		t.Fatal("取消应报错")
	}
	info, statErr := os.Stat(local + ".part")
	if statErr != nil || info.Size() == 0 || info.Size() >= int64(len(data)) {
		t.Errorf(".part 应保留部分内容: %v %v", info, statErr)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Error("取消后目标文件不应出现")
	}
	// 续传补齐
	if err := c.DownloadCtx(context.Background(), "/big.bin", local, nil, nil); err != nil {
		t.Fatal("续传:", err)
	}
	got, _ := os.ReadFile(local)
	if len(got) != len(data) {
		t.Error("续传后大小不对")
	}
}

// 源被截断：实际读到的比总量少，copyCtx 应报错而不是当成功。
func TestCopyCtxTruncatedSource(t *testing.T) {
	var dst strings.Builder
	err := copyCtx(context.Background(), &dst, strings.NewReader("abc"), 0, 10, nil)
	if err == nil {
		t.Fatal("截断应报错")
	}
}

// 同名不同源：先下 A 取消留 .part，再把 B 下到同一本地路径，
// 不能把 A 的前半段拼到 B 上，应从头传 B。
func TestDownloadResumeDifferentSource(t *testing.T) {
	c := memClient(t)
	dataB := []byte(strings.Repeat("B", 2<<20))
	dataA := []byte(strings.Repeat("A", 2<<20))
	srcB := filepath.Join(t.TempDir(), "b.bin")
	os.WriteFile(srcB, dataB, 0o600)
	if err := c.Upload(srcB, "/b.bin", nil); err != nil {
		t.Fatal(err)
	}
	srcA := filepath.Join(t.TempDir(), "a.bin")
	os.WriteFile(srcA, dataA, 0o600)
	if err := c.Upload(srcA, "/a.bin", nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "f.bin")
	ctx, cancel := context.WithCancel(context.Background())
	_ = c.DownloadCtx(ctx, "/a.bin", local, func(done, total int64) {
		if done > 0 {
			cancel()
		}
	}, nil)
	if info, err := os.Stat(local + ".part"); err != nil || info.Size() == 0 {
		t.Fatalf(".part 应保留部分内容: %v %v", info, err)
	}
	if err := c.DownloadCtx(context.Background(), "/b.bin", local, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(local)
	if string(got) != string(dataB) {
		t.Error("换源后应从头传，结果混入了 A 的内容")
	}
}

// WriteFile 原子保存：内容写对、原权限保留、不留临时文件。
// 用真实文件系统 SFTP（内存 handler 权限固定，验不了 chmod）。
func TestWriteFileAtomicKeepsMode(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "app.conf")
	os.WriteFile(target, []byte("old"), 0o640)
	os.Chmod(target, 0o640)
	clientConn, serverConn := net.Pipe()
	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	t.Cleanup(func() { server.Close() })
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	t.Cleanup(func() { c.Close() })
	if err := c.WriteFile(target, []byte("new content")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); string(data) != "new content" {
		t.Errorf("内容 = %q", data)
	}
	if info, _ := os.Stat(target); runtime.GOOS != "windows" && info.Mode().Perm() != 0o640 {
		t.Errorf("权限 = %o, want 640", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(root)
	for _, en := range entries {
		if en.Name() != "app.conf" {
			t.Errorf("留下临时文件 %s", en.Name())
		}
	}
}

var errFake = errors.New("fake error")

type fakeRenamer struct {
	posixErr  error
	removeErr error
	renameErr map[string]error // key: old+"->"+new
	removed   []string
	renamed   []string
}

func (f *fakeRenamer) PosixRename(old, new string) error { return f.posixErr }
func (f *fakeRenamer) Rename(old, new string) error {
	f.renamed = append(f.renamed, old+"->"+new)
	if f.renameErr != nil {
		return f.renameErr[old+"->"+new]
	}
	return nil
}
func (f *fakeRenamer) Remove(p string) error {
	f.removed = append(f.removed, p)
	return f.removeErr
}

// PosixRename 不支持且替换失败时，原文件要恢复、新内容临时文件不能删。
func TestRenameReplaceFallbackKeepsBoth(t *testing.T) {
	f := &fakeRenamer{
		posixErr:  errFake,
		renameErr: map[string]error{"/d/app.conf.tmp->/d/app.conf": errFake},
	}
	err := renameReplace(f, "/d/app.conf.tmp", "/d/app.conf", true)
	if err == nil {
		t.Fatal("替换失败应报错")
	}
	for _, p := range f.removed {
		if p == "/d/app.conf.tmp" || p == "/d/app.conf" {
			t.Errorf("失败时删了 %s，全部删除记录 %v", p, f.removed)
		}
	}
	// 原文件应先移去备份、失败后移回。
	joined := strings.Join(f.renamed, " ")
	if !strings.Contains(joined, "/d/app.conf->/d/app.conf.tmp.") ||
		!strings.Contains(joined, ".bak->/d/app.conf") {
		t.Errorf("备份/恢复 rename 不对: %v", f.renamed)
	}
	if !strings.Contains(err.Error(), "/d/app.conf.tmp") {
		t.Errorf("错误应给出保留的临时文件路径: %v", err)
	}
}

// 同一目标的传输锁：第二个要等第一个释放，等待中取消能退出。
func TestLockPartTargetSerializes(t *testing.T) {
	release1, err := lockPaths(context.Background(), 101, "down", []string{"/tmp/x.bin"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := lockPaths(ctx, 102, "down", []string{"/tmp/x.bin"}); err == nil {
		t.Error("同目标第二个锁应等到超时")
	}
	// 不同目标不互等。
	releaseOther, err := lockPaths(context.Background(), 103, "down", []string{"/tmp/y.bin"})
	if err != nil {
		t.Fatal(err)
	}
	releaseOther()
	release1()
	release2, err := lockPaths(context.Background(), 101, "down", []string{"/tmp/x.bin"})
	if err != nil {
		t.Fatal(err)
	}
	release2()
}

// 同一本地目标的不同写法（多余分隔符、Windows 下大小写与斜杠方向）
// 必须算同一把锁，否则重复下载绕过串行保护。
// GOOS 做参数，Windows 分支在 Linux CI 也能测。
func TestDownKeyNormalizes(t *testing.T) {
	if downKey("/tmp//a/x.bin") != downKey("/tmp/a/x.bin") {
		t.Error("多余分隔符应归一")
	}
	if downKeyFor("windows", `C:\Users\A\Desktop\LiteShell\mihomo`) !=
		downKeyFor("windows", "c:/users/a/desktop/liteshell/mihomo") {
		t.Error("Windows 大小写与斜杠方向应归一")
	}
	if downKeyFor("windows", `C:\Users\A\..\A\x.bin`) != downKeyFor("windows", `c:\users\a\x.bin`) {
		t.Error("Windows .. 段应归一")
	}
	if downKeyFor("windows", `\\Server\Share\X.bin`) != downKeyFor("windows", "//server/share/x.bin") {
		t.Error("Windows UNC 前缀与大小写应归一")
	}
	if downKeyFor("windows", `C:\..\x.bin`) != downKeyFor("windows", `c:\x.bin`) {
		t.Error("Windows 盘符根 .. 不能越过根目录")
	}
	if downKeyFor("windows", `\\Server\Share\..\x.bin`) != downKeyFor("windows", `\\server\share\x.bin`) {
		t.Error("Windows UNC .. 不能越过共享名")
	}
	if downKeyFor("linux", "/tmp/A/x.bin") == downKeyFor("linux", "/tmp/a/x.bin") {
		t.Error("Linux 路径分大小写，不能归一成同一把锁")
	}
}

// 同一本地目标并发下载：第二个必须等第一个完成才开始报进度，
// 不能共写同一 .part（真机重复下载回归）。
func TestConcurrentDownloadSameTargetSerializes(t *testing.T) {
	c := memClient(t)
	data := strings.Repeat("x", 4<<20)
	if err := c.WriteFile("/big.bin", []byte(data)); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "big.bin")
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
	go func() { errs <- c.DownloadCtx(context.Background(), "/big.bin", local, firstProgress, nil) }()
	time.Sleep(100 * time.Millisecond) // 等第一个拿到锁并卡在进度回调
	go func() { errs <- c.DownloadCtx(context.Background(), "/big.bin", local, secondProgress, nil) }()
	select {
	case <-secondProgressed:
		t.Fatal("第二个同目标下载在第一个完成前就开始了")
	case <-time.After(300 * time.Millisecond):
	}
	close(releaseFirst)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(local)
	if err != nil || string(got) != data {
		t.Errorf("最终文件不完整: len=%d err=%v", len(got), err)
	}
}

// 下载保留远程权限位，.part 期间不放宽。
func TestDownloadPreservesPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位")
	}
	c := fsClient(t)
	remote := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(remote, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chmod(remote, 0o600)
	local := filepath.Join(t.TempDir(), "key.pem")
	if err := c.DownloadCtx(context.Background(), remote, local, nil, nil); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(local)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("下载后权限 = %v err=%v, want 0600", fi.Mode().Perm(), err)
	}
}

// 上传保留本地权限位。
func TestUploadPreservesPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位")
	}
	c := fsClient(t)
	local := filepath.Join(t.TempDir(), "run.sh")
	if err := os.WriteFile(local, []byte("#!/bin/sh\n"), 0o751); err != nil {
		t.Fatal(err)
	}
	os.Chmod(local, 0o751)
	remote := filepath.Join(t.TempDir(), "run.sh")
	if err := c.UploadCtx(context.Background(), local, remote, nil, nil); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(remote)
	if err != nil || fi.Mode().Perm() != 0o751 {
		t.Errorf("上传后权限 = %v err=%v, want 0751", fi.Mode().Perm(), err)
	}
}

// 编辑器冲突检测：打开后远程被改，带基线保存不覆盖。
func TestWriteFileCheckedConflict(t *testing.T) {
	c := memClient(t)
	if err := c.WriteFile("/a.conf", []byte("v1")); err != nil {
		t.Fatal(err)
	}
	baseline := ContentHash([]byte("v1"))
	if err := c.WriteFile("/a.conf", []byte("v2 by other")); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteFileChecked("/a.conf", []byte("mine"), baseline); !errors.Is(err, ErrRemoteChanged) {
		t.Fatalf("冲突应返回 ErrRemoteChanged, got %v", err)
	}
	cur, _ := c.ReadFile("/a.conf", 1024)
	if string(cur) != "v2 by other" {
		t.Errorf("冲突时不应覆盖, 现内容 %q", cur)
	}
	// 基线一致正常保存；空基线强制覆盖。
	if err := c.WriteFileChecked("/a.conf", []byte("mine"), ContentHash(cur)); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteFile("/a.conf", []byte("v3")); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteFileChecked("/a.conf", []byte("forced"), ""); err != nil {
		t.Fatal(err)
	}
}

// 取消打断阻塞读：源一直不回数据时取消应立刻返回。
type blockingReader struct{ closed chan struct{} }

func (r *blockingReader) Read([]byte) (int, error) {
	<-r.closed
	return 0, errors.New("closed")
}
func (r *blockingReader) Close() error {
	select {
	case <-r.closed:
	default:
		close(r.closed)
	}
	return nil
}

func TestCopyCtxCancelInterruptsBlockedRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := &blockingReader{closed: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- copyCtx(ctx, &strings.Builder{}, src, 0, 100, nil) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("取消应返回 context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消没打断阻塞读")
	}
}

// 重命名不覆盖已有目标、禁 ./..；目录目标碰撞预检。
func TestRenameGuardsAndCollisions(t *testing.T) {
	c := memClient(t)
	if err := c.WriteFile("/a.txt", []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteFile("/b.txt", []byte("b")); err != nil {
		t.Fatal(err)
	}
	if err := c.Rename("/a.txt", "/b.txt"); err == nil {
		t.Error("重命名到已存在目标应报错")
	}
	if err := c.Rename("/a.txt", "/.."); err == nil {
		t.Error("重命名到 .. 应报错")
	}
	if ok, err := c.ExistsErr("/nope.txt"); ok || err != nil {
		t.Errorf("不存在应 (false,nil), got (%v,%v)", ok, err)
	}
	items := []string{"/x/A.txt", "/x/a.txt"}
	if err := checkCollisions(items, func(s string) string { return s }); err == nil {
		t.Error("大小写碰撞应报错")
	}
}
