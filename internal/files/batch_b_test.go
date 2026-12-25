package files

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// realSFTPClient 起真文件系统 SFTP 服务，目录链接行为与 OpenSSH 一致。
func realSFTPClient(t *testing.T) *Client {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) == "pw" {
			return nil, nil
		}
		return nil, fmt.Errorf("bad password")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for chReq := range chans {
					ch, inReqs, err := chReq.Accept()
					if err != nil {
						continue
					}
					go func() {
						for req := range inReqs {
							if req.Type != "subsystem" {
								req.Reply(false, nil)
								continue
							}
							req.Reply(true, nil)
							srv, err := sftp.NewServer(ch)
							if err != nil {
								return
							}
							srv.Serve()
							return
						}
					}()
				}
			}()
		}
	}()
	conn, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User: "root", Auth: []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c, _, err := NewTimeout(conn, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetIdentity("test-server")
	t.Cleanup(func() { c.Close() })
	return c
}

func TestRootDirTargetsStayUnderPlaceholder(t *testing.T) {
	base := filepath.Join("dl")
	if got := LocalTarget(base, "/", "/"); got != filepath.Join(base, "_") {
		t.Fatalf("根目录落点 = %q", got)
	}
	if got := LocalTarget(base, "/", "/etc/hosts"); got != filepath.Join(base, "_", "etc", "hosts") {
		t.Fatalf("根目录子项落点 = %q", got)
	}
	if got := LocalTarget(base, "/root/work/", "/root/work/sub/a.txt"); got != filepath.Join(base, "work", "sub", "a.txt") {
		t.Fatalf("带尾斜杠根落点 = %q", got)
	}
	if got := RemoteTarget("/root", "/", "/etc/hosts"); got != "/root/_/etc/hosts" {
		t.Fatalf("本地根目录上传落点 = %q", got)
	}
}

func TestPartLockNestedAndPartSuffixConflict(t *testing.T) {
	ctx := context.Background()
	releaseDir, err := lockPaths(ctx, 1, "up:id", []string{"/root/proj"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		release, err := lockPaths(ctx, 2, "up:id", []string{"/root/proj/sub/file", "/root/proj/sub/file.part", "/root/proj/sub/file.part.meta"})
		if err == nil {
			release()
		}
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("嵌套目标没被目录锁挡住")
	case <-time.After(100 * time.Millisecond):
	}
	releaseDir()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	releaseFile, err := lockPaths(ctx, 3, "up:id", []string{"/a/f", "/a/f.part", "/a/f.part.meta"})
	if err != nil {
		t.Fatal(err)
	}
	defer releaseFile()
	ctx2, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := lockPaths(ctx2, 4, "up:id", []string{"/a/f.part", "/a/f.part.part", "/a/f.part.part.meta"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("目标与另一传输 .part 冲突应等待，got %v", err)
	}
	// 同一传输内部的目录锁与文件锁不自锁。
	releaseSame, err := lockPaths(ctx, 3, "up:id", []string{"/a/f/sub"})
	if err != nil {
		t.Fatal(err)
	}
	releaseSame()
}

func TestPartLockCancelledBeforeAcquireDoesNotRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lockPaths(ctx, 9, "up:id", []string{"/x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消应直接返回，got %v", err)
	}
}

func TestDownloadDirSymlinkPrecheck(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	src := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(src, []byte(strings.Repeat("a", 1000)), 0o600)
	if err := c.c.MkdirAll("/tree/sub"); err != nil {
		t.Fatal(err)
	}
	if err := c.UploadCtx(context.Background(), src, "/tree/real.txt", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.c.Symlink("real.txt", "/tree/link.txt"); err != nil {
		t.Fatal(err)
	}
	if err := c.c.Symlink("sub", "/tree/linkdir"); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	err := c.DownloadDirCtx(context.Background(), "/tree", dst, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("指向目录的链接应在预扫描拒绝，got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "tree", "real.txt")); !os.IsNotExist(err) {
		t.Fatal("预扫描失败前不应已下载文件")
	}
}

// 经符号链接别名上传同一文件也要串行，锁键按解析后的父目录算。
func TestConcurrentUploadAliasSerializes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("别名解析是远程 POSIX 路径语义，本地 Windows 文件系统不适用")
	}
	c := realSFTPClient(t)
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	linkDir := filepath.Join(root, "link")
	os.MkdirAll(realDir, 0o755)
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "big.bin")
	os.WriteFile(local, []byte(strings.Repeat("x", 4<<20)), 0o600)
	releaseFirst := make(chan struct{})
	var once sync.Once
	errs := make(chan error, 2)
	go func() {
		errs <- c.UploadCtx(context.Background(), local, filepath.ToSlash(filepath.Join(realDir, "big.bin")), func(done, total int64) {
			once.Do(func() { <-releaseFirst })
		}, nil)
	}()
	time.Sleep(150 * time.Millisecond)
	secondProgressed := make(chan struct{}, 1)
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		errs <- c.UploadCtx(ctx2, local, filepath.ToSlash(filepath.Join(linkDir, "big.bin")), func(done, total int64) {
			select {
			case secondProgressed <- struct{}{}:
			default:
			}
		}, nil)
	}()
	select {
	case <-secondProgressed:
		t.Fatal("别名路径第二个上传没被串行挡住")
	case <-time.After(300 * time.Millisecond):
	}
	cancel2()
	close(releaseFirst)
	var cancelled, succeeded int
	for i := 0; i < 2; i++ {
		err := <-errs
		if errors.Is(err, context.Canceled) {
			cancelled++
		} else if err == nil {
			succeeded++
		} else {
			t.Fatal(err)
		}
	}
	if cancelled != 1 || succeeded != 1 {
		t.Fatalf("cancelled=%d succeeded=%d", cancelled, succeeded)
	}
}
