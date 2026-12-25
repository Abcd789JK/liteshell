package files

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// blockingSFTP 可按路径卡住读、写、列目录/Stat、命令阶段，模拟服务器假死。
type blockingSFTP struct {
	inner   sftp.Handlers
	entered chan string
	release chan struct{}
	once    sync.Once

	blockRead  atomic.Bool
	readPath   string
	blockWrite atomic.Bool
	writePath  string
	blockList  atomic.Bool
	listPath   string
	listMethod string
	blockCmd   atomic.Bool
	cmdPath    string
	cmdMethod  string
}

func newBlockingSFTP() *blockingSFTP {
	return &blockingSFTP{
		inner:   sftp.InMemHandler(),
		entered: make(chan string, 32),
		release: make(chan struct{}),
	}
}

func (b *blockingSFTP) unblock() { b.once.Do(func() { close(b.release) }) }

func (b *blockingSFTP) wait(kind, path string) {
	select {
	case b.entered <- kind + " " + path:
	default:
	}
	<-b.release
}

func (b *blockingSFTP) handlers() sftp.Handlers {
	return sftp.Handlers{
		FileGet:  blockingReaderHandler{b},
		FilePut:  blockingWriterHandler{b},
		FileCmd:  blockingCmdHandler{b},
		FileList: blockingListHandler{b},
	}
}

type blockingReaderHandler struct{ b *blockingSFTP }

func (h blockingReaderHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	ra, err := h.b.inner.FileGet.Fileread(r)
	if err != nil {
		return nil, err
	}
	return &blockingReaderAt{inner: ra, b: h.b, path: r.Filepath}, nil
}

type blockingReaderAt struct {
	inner io.ReaderAt
	b     *blockingSFTP
	path  string
}

func (r *blockingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if r.b.blockRead.Load() && r.path == r.b.readPath {
		r.b.wait("read", r.path)
	}
	return r.inner.ReadAt(p, off)
}

type blockingWriterHandler struct{ b *blockingSFTP }

func (h blockingWriterHandler) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	wa, err := h.b.inner.FilePut.Filewrite(r)
	if err != nil {
		return nil, err
	}
	return &blockingWriterAt{inner: wa, b: h.b, path: r.Filepath}, nil
}

type blockingWriterAt struct {
	inner io.WriterAt
	b     *blockingSFTP
	path  string
}

func (w *blockingWriterAt) WriteAt(p []byte, off int64) (int, error) {
	if w.b.blockWrite.Load() && w.path == w.b.writePath {
		w.b.wait("write", w.path)
	}
	return w.inner.WriteAt(p, off)
}

type blockingListHandler struct{ b *blockingSFTP }

func (h blockingListHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if h.b.blockList.Load() && r.Filepath == h.b.listPath && (h.b.listMethod == "" || r.Method == h.b.listMethod) {
		h.b.wait("list", r.Filepath)
	}
	return h.b.inner.FileList.Filelist(r)
}

type blockingCmdHandler struct{ b *blockingSFTP }

func (h blockingCmdHandler) Filecmd(r *sftp.Request) error {
	if h.b.blockCmd.Load() && r.Filepath == h.b.cmdPath && (h.b.cmdMethod == "" || r.Method == h.b.cmdMethod) {
		h.b.wait("cmd", r.Filepath)
	}
	return h.b.inner.FileCmd.Filecmd(r)
}

// sshSFTPClient 起一个真 SSH + SFTP 子系统服务，父客户端走 NewTimeout，
// 与生产路径一致（自持 session 通道、可再开独占传输通道）。
func sshSFTPClient(t *testing.T, b *blockingSFTP) *Client {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == "pw" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	t.Cleanup(b.unblock)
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
							srv := sftp.NewRequestServer(ch, b.handlers())
							srv.Serve()
							return
						}
					}()
				}
			}()
		}
	}()
	conn, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            "root",
		Auth:            []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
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

func waitEntered(t *testing.T, b *blockingSFTP, prefix string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-b.entered:
			if strings.HasPrefix(got, prefix) {
				return
			}
		case <-deadline:
			t.Fatalf("没等到阻塞阶段 %q", prefix)
		}
	}
}

func runWithGuard(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s 挂住了", what)
		return nil
	}
}

// 上传写阻塞时取消：立刻返回，父客户端仍可用（独占通道被关，不误伤）。
func TestUploadCancelInterruptsBlockedWrite(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	local := filepath.Join(t.TempDir(), "up.bin")
	os.WriteFile(local, []byte(strings.Repeat("x", 1<<20)), 0o600)
	b.writePath = "/up.bin.part"
	b.blockWrite.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.UploadCtx(ctx, local, "/up.bin", nil, nil) }()
	waitEntered(t, b, "write ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断阻塞写")
	}
	b.blockWrite.Store(false)
	b.unblock()
	if err := c.Mkdir("/after"); err != nil {
		t.Fatalf("取消后父客户端应仍可用：%v", err)
	}
}

// 下载读阻塞时取消：立刻返回，父客户端仍可用。
func TestDownloadCancelInterruptsBlockedRead(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	src := filepath.Join(t.TempDir(), "down.bin")
	os.WriteFile(src, []byte(strings.Repeat("y", 1<<20)), 0o600)
	if err := c.UploadCtx(context.Background(), src, "/down.bin", nil, nil); err != nil {
		t.Fatal(err)
	}
	b.readPath = "/down.bin"
	b.blockRead.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	local := filepath.Join(t.TempDir(), "down.bin")
	done := make(chan error, 1)
	go func() { done <- c.DownloadCtx(ctx, "/down.bin", local, nil, nil) }()
	waitEntered(t, b, "read ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断阻塞读")
	}
	b.blockRead.Store(false)
	b.unblock()
	if _, err := c.List("/"); err != nil {
		t.Fatalf("取消后父客户端应仍可用：%v", err)
	}
}

// 写停滞超过 stallTimeout：自动中止并保留 .part，父客户端仍可用。
func TestUploadStallInterruptsBlockedWrite(t *testing.T) {
	old := stallTimeout
	stallTimeout = 300 * time.Millisecond
	defer func() { stallTimeout = old }()
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	local := filepath.Join(t.TempDir(), "up.bin")
	os.WriteFile(local, []byte(strings.Repeat("x", 1<<20)), 0o600)
	b.writePath = "/up.bin.part"
	b.blockWrite.Store(true)
	err := runWithGuard(t, "停滞上传", func() error {
		return c.UploadCtx(context.Background(), local, "/up.bin", nil, nil)
	})
	if err == nil || !strings.Contains(err.Error(), "停滞") {
		t.Fatalf("应报停滞，got %v", err)
	}
	b.blockWrite.Store(false)
	b.unblock()
	if err := c.Mkdir("/after"); err != nil {
		t.Fatalf("停滞中止后父客户端应仍可用：%v", err)
	}
}

// 前置 Stat 阻塞时取消也要立刻返回，不能只 copy 阶段可取消。
func TestDownloadCancelDuringStat(t *testing.T) {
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
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.DownloadCtx(ctx, "/stage.bin", filepath.Join(t.TempDir(), "stage.bin"), nil, nil)
	}()
	waitEntered(t, b, "list ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断 Stat 阶段")
	}
}

// 续传哈希读 .part 阻塞时取消也要返回。
func TestUploadCancelDuringResumeHash(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	data := []byte(strings.Repeat("z", 1<<20))
	local := filepath.Join(t.TempDir(), "up.bin")
	os.WriteFile(local, data, 0o600)
	part := filepath.Join(t.TempDir(), "part.bin")
	os.WriteFile(part, data[:4000], 0o600)
	if err := c.UploadCtx(context.Background(), part, "/up.bin.part", nil, nil); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(local)
	m := metaFor(local, info)
	m.Identity = c.identity
	if err := c.writeRemoteMeta("/up.bin.part", m); err != nil {
		t.Fatal(err)
	}
	b.readPath = "/up.bin.part"
	b.blockRead.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.UploadCtx(ctx, local, "/up.bin", nil, nil) }()
	waitEntered(t, b, "read ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断续传哈希")
	}
}

// copy 刚完成、rename 前取消：不覆盖目标。
func TestUploadCancelBeforeRenameKeepsTarget(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	old := filepath.Join(t.TempDir(), "old.bin")
	os.WriteFile(old, []byte("old"), 0o600)
	if err := c.UploadCtx(context.Background(), old, "/f.bin", nil, nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "new.bin")
	data := []byte(strings.Repeat("n", 100000))
	os.WriteFile(local, data, 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	err := c.UploadCtx(ctx, local, "/f.bin", func(done, total int64) {
		if done == total {
			cancel()
		}
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("rename 前取消应返回 context.Canceled，got %v", err)
	}
	back := filepath.Join(t.TempDir(), "back.bin")
	if err := c.DownloadCtx(context.Background(), "/f.bin", back, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(back)
	if string(got) != "old" {
		t.Fatalf("取消后目标被覆盖了：%q", got)
	}
}

// 目录上传 Mkdir 阻塞、目录下载 List 阻塞时取消都要返回。
func TestDirTransferCancelDuringStages(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	root := filepath.Join(t.TempDir(), "tree")
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	b.cmdPath = "/tree/sub"
	b.cmdMethod = "Mkdir"
	b.blockCmd.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.UploadDirCtx(ctx, root, "/", nil, nil) }()
	waitEntered(t, b, "cmd ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("目录上传取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断目录上传 Mkdir 阶段")
	}
	b.blockCmd.Store(false)
	b.unblock()
	if err := c.UploadDirCtx(context.Background(), root, "/", nil, nil); err != nil {
		t.Fatal(err)
	}
	// 下载侧：List 阻塞。release 已关，换一套阻塞器状态不够，单独起客户端。
	b2 := newBlockingSFTP()
	c2 := sshSFTPClient(t, b2)
	if err := c2.UploadDirCtx(context.Background(), root, "/", nil, nil); err != nil {
		t.Fatal(err)
	}
	b2.listPath = "/tree/sub"
	b2.listMethod = "List"
	b2.blockList.Store(true)
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { done2 <- c2.DownloadDirCtx(ctx2, "/tree", t.TempDir(), nil, nil) }()
	waitEntered(t, b2, "list ")
	cancel2()
	select {
	case err := <-done2:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("目录下载取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断目录下载 List 阶段")
	}
}

// 递归 chmod 的 Setstat 阻塞时取消也要返回。
func TestChmodRecursiveCancelDuringSetstat(t *testing.T) {
	b := newBlockingSFTP()
	c := sshSFTPClient(t, b)
	root := filepath.Join(t.TempDir(), "tree")
	os.MkdirAll(root, 0o755)
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o600)
	if err := c.UploadDirCtx(context.Background(), root, "/", nil, nil); err != nil {
		t.Fatal(err)
	}
	b.cmdPath = "/tree/f.txt"
	b.cmdMethod = "Setstat"
	b.blockCmd.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.ChmodRecursiveCtx(ctx, "/tree", 0o755)
		done <- err
	}()
	waitEntered(t, b, "cmd ")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled，got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("取消没打断递归 chmod")
	}
}
