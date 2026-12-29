package files

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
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

// 7：根与一切绝对路径重叠，目录锁锁根时嵌套文件不能绕过。
func TestPathsOverlapRoot(t *testing.T) {
	for _, tc := range [][2]string{
		{"/", "/etc"}, {"/etc", "/"}, {"/", "/"}, {"/a", "/a/b"}, {"/a/b", "/a"},
	} {
		if !pathsOverlap(tc[0], tc[1]) {
			t.Errorf("pathsOverlap(%q,%q) 应为真", tc[0], tc[1])
		}
	}
	for _, tc := range [][2]string{{"/a", "/ab"}, {"/a/b", "/a/c"}} {
		if pathsOverlap(tc[0], tc[1]) {
			t.Errorf("pathsOverlap(%q,%q) 应为假", tc[0], tc[1])
		}
	}
}

// 疑3：darwin 下载锁小写+NFC；Linux 不归一。
func TestDownKeyDarwin(t *testing.T) {
	if downKeyFor("darwin", "/Users/A/Café.bin") != downKeyFor("darwin", "/users/a/café.bin") {
		t.Error("darwin 大小写与 NFC/NFD 应同锁")
	}
	if downKeyFor("linux", "/tmp/A.bin") == downKeyFor("linux", "/tmp/a.bin") {
		t.Error("linux 不应小写归一")
	}
}

// 疑7：重名 NFC 规范化，é 与 e+组合重音算冲突。
func TestCheckCollisionsNFC(t *testing.T) {
	items := []string{"/x/café.txt", "/x/café.txt"}
	if err := checkCollisions(items, func(s string) string { return s }); err == nil {
		t.Fatal("NFC 等价名字应报冲突")
	}
}

// 疑2：tar token 只认 hex，恶意 token 不进 rm -rf。
func TestTarTokenValidation(t *testing.T) {
	good := TarExtractCmdToken("/srv/app", "/tmp/p.tgz", "a1b2c3d4e5f6", true)
	if !strings.Contains(good, ".liteshell-staging-a1b2c3d4e5f6") {
		t.Fatalf("合法 token 应正常拼命令: %s", good)
	}
	for _, bad := range []string{"../../etc", "abc;rm -rf /", "a/b", "zzzzzzzz", "abc"} {
		cmd := TarExtractCmdToken("/srv/app", "/tmp/p.tgz", bad, true)
		if strings.Contains(cmd, "tar -x") || strings.Contains(cmd, bad) {
			t.Errorf("非法 token %q 不应进解压命令: %s", bad, cmd)
		}
		clean := TarCleanupCmd("/srv/app", "/tmp/p.tgz", bad)
		if strings.Contains(clean, "rm -rf") || strings.Contains(clean, bad) {
			t.Errorf("非法 token %q 不应进清理 rm -rf: %s", bad, clean)
		}
	}
	if clean := TarCleanupCmd("/srv/app", "/tmp/p.tgz", "a1b2c3d4e5f6"); !strings.Contains(clean, "rm -rf") {
		t.Errorf("合法 token 清理应含 rm -rf: %s", clean)
	}
}

// 18：超长段名预检，含 .part/.part.meta 后缀按字节算。
func TestCheckSegmentsLongNames(t *testing.T) {
	if err := checkSegmentName(strings.Repeat("a", 245), ".part.meta"); err != nil {
		t.Errorf("245+.part.meta=255 应放行: %v", err)
	}
	if err := checkSegmentName(strings.Repeat("a", 246), ".part.meta"); err == nil {
		t.Error("246+.part.meta>255 应拒绝")
	}
	if err := checkSegmentName(strings.Repeat("a", 251), ".part"); err == nil {
		t.Error("251+.part>255 应拒绝")
	}
	// 多字节按字节计：86 个汉字=258 字节。
	if err := checkSegmentName(strings.Repeat("汉", 86), ""); err == nil {
		t.Error("多字节超 255 应拒绝")
	}
	if err := checkSegments("ok/"+strings.Repeat("b", 256)+"/f.txt", true); err == nil {
		t.Error("中间目录段超长应拒绝")
	}
	if err := checkSegments("ok/f.txt", true); err != nil {
		t.Errorf("正常路径应放行: %v", err)
	}
}

// 18 单文件：上传/下载目标名太长在传输前拒绝。
func TestSingleTransferLongNameRejected(t *testing.T) {
	c := memClient(t)
	local := filepath.Join(t.TempDir(), "f.bin")
	os.WriteFile(local, []byte("x"), 0o600)
	long := strings.Repeat("a", 246)
	if err := c.UploadCtx(context.Background(), local, "/"+long, nil, nil); err == nil ||
		!strings.Contains(err.Error(), "255") {
		t.Fatalf("上传超长名应预检拒绝: %v", err)
	}
	if err := c.WriteFile("/f.bin", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := c.DownloadCtx(context.Background(), "/f.bin",
		filepath.Join(t.TempDir(), long), nil, nil); err == nil ||
		!strings.Contains(err.Error(), "255") {
		t.Fatalf("下载超长名应预检拒绝: %v", err)
	}
}

// 18 目录预扫：整单拒绝且不落半棵树。
func TestDirTransferLongNamePrescan(t *testing.T) {
	long := strings.Repeat("a", 246)
	// 上传：本地目录含超长文件名，远程根不应被建出来。
	c := memClient(t)
	srcDir := filepath.Join(t.TempDir(), "tree")
	os.MkdirAll(srcDir, 0o755)
	os.WriteFile(filepath.Join(srcDir, long), []byte("x"), 0o600)
	if err := c.UploadDirCtx(context.Background(), srcDir, "/up", nil, nil); err == nil {
		t.Fatal("上传目录含超长名应预扫拒绝")
	}
	if ok, _ := c.ExistsErr("/up"); ok {
		t.Error("预扫拒绝后远程不应留下半棵树")
	}
	// 下载：远程目录含超长文件名，本地不应建树。
	if err := c.c.MkdirAll("/tree"); err != nil {
		t.Fatal(err)
	}
	f, err := c.c.Create("/tree/" + long)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("x"))
	f.Close()
	localBase := t.TempDir()
	if err := c.DownloadDirCtx(context.Background(), "/tree", localBase, nil, nil); err == nil {
		t.Fatal("下载目录含超长名应预扫拒绝")
	}
	if _, err := os.Lstat(filepath.Join(localBase, "tree")); !os.IsNotExist(err) {
		t.Errorf("预扫拒绝后本地不应留下半棵树: %v", err)
	}
}

// 3+5+疑3：末级链接链解析到底、环与失败 fail-closed、锁键归一小写。
func TestResolveRemotePathChainCycleFailClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接语义在 unix 测")
	}
	c := fsClient(t)
	root := t.TempDir()
	// macOS TempDir 在 /var 下（/var→/private/var），解析结果带
	// /private 前缀；期望先规范化根目录，与产品解析口径一致。
	if eval, err := filepath.EvalSymlinks(root); err == nil {
		root = eval
	}
	real := filepath.Join(root, "Real.txt")
	os.WriteFile(real, []byte("x"), 0o600)
	link2 := filepath.Join(root, "link2")
	link1 := filepath.Join(root, "link1")
	if err := os.Symlink("Real.txt", link2); err != nil {
		t.Skip(err)
	}
	os.Symlink("link2", link1)
	if got, err := c.ResolveRemotePathErr(link1); err != nil || got != real {
		t.Fatalf("链接链应解析到底: %q, %v, want %q", got, err, real)
	}
	// 中间目录链接也要解析。
	sub := filepath.Join(root, "sub")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "f.txt"), []byte("x"), 0o600)
	os.Symlink("sub", filepath.Join(root, "dirlink"))
	if got, err := c.ResolveRemotePathErr(filepath.Join(root, "dirlink", "f.txt")); err != nil ||
		got != filepath.Join(sub, "f.txt") {
		t.Fatalf("中间链接应解析: %q, %v", got, err)
	}
	// 锁键：别名与真名同键且小写。
	scope := &transferScope{client: c}
	if scope.remoteLockPath(link1) != scope.remoteLockPath(real) {
		t.Errorf("链接别名与真名应同锁: %q vs %q",
			scope.remoteLockPath(link1), scope.remoteLockPath(real))
	}
	if got := scope.remoteLockPath(real); got != strings.ToLower(got) {
		t.Errorf("远程锁键应小写: %q", got)
	}
	// 环：Err 版报错，旧签名返回 "/" 让保护目录检查挡下。
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	os.Symlink("b", a)
	os.Symlink("a", b)
	if _, err := c.ResolveRemotePathErr(a); err == nil {
		t.Fatal("链接环应报错")
	}
	if got := c.ResolveRemotePath(a); got != "/" || !IsProtectedPath(got) {
		t.Fatalf("链接环旧签名应 fail-closed 返回 /: %q", got)
	}
	if scope.remoteLockPath(a) != scope.remoteLockPath(b) {
		t.Error("环上别名应同锁")
	}
	// 不存在/相对路径：同样 fail-closed，不退回原路径。
	if _, err := c.ResolveRemotePathErr(filepath.Join(root, "nope")); err == nil {
		t.Fatal("不存在路径应报错")
	}
	if got := c.ResolveRemotePath("etc/passwd"); got != "/" {
		t.Fatalf("相对路径应 fail-closed: %q", got)
	}
}

// 12：Chmod Lstat 出错拒绝，不把 chmod 打出去。
type failLstatLister struct{ inner sftp.FileLister }

func (l failLstatLister) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	return l.inner.Filelist(r)
}

// Lstat 实现 LstatFileLister 接口，否则服务端把 Lstat 当 Stat 处理。
func (l failLstatLister) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	return nil, errors.New("lstat boom")
}

type countingCmd struct {
	inner   sftp.FileCmder
	setstat atomic.Int64
}

func (c *countingCmd) Filecmd(r *sftp.Request) error {
	if r.Method == "Setstat" {
		c.setstat.Add(1)
	}
	return c.inner.Filecmd(r)
}

func TestChmodLstatErrorRefuses(t *testing.T) {
	handlers := sftp.InMemHandler()
	cmd := &countingCmd{inner: handlers.FileCmd}
	handlers.FileList = failLstatLister{handlers.FileList}
	handlers.FileCmd = cmd
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, handlers)
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	defer c.Close()
	if err := c.CreateFile("/a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := c.Chmod("/a.txt", 0o755); err == nil {
		t.Fatal("Lstat 出错时 Chmod 应拒绝")
	}
	if cmd.setstat.Load() != 0 {
		t.Fatal("Lstat 出错时不应发出 Setstat")
	}
}

// 15：Count/Chmod 文件根返回单项。
func TestCountChmodFileRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 权限位在 unix 测")
	}
	c := fsClient(t)
	p := filepath.Join(t.TempDir(), "one.txt")
	os.WriteFile(p, []byte("x"), 0o644)
	if n, err := c.CountRecursive(p); err != nil || n != 1 {
		t.Fatalf("文件根 Count = %d, %v, want 1", n, err)
	}
	if n, err := c.ChmodRecursive(p, 0o600); err != nil || n != 1 {
		t.Fatalf("文件根 ChmodRecursive = %d, %v, want 1", n, err)
	}
	if info, _ := os.Stat(p); PermBits(info.Mode()) != 0o600 {
		t.Errorf("文件根权限应已改: %04o", PermBits(info.Mode()))
	}
}

// 11：renameReplace 回退前 Lstat 复查，exists 过期也按现状走。
type lstatRenamer struct {
	fakeRenamer
	lstat func(string) (os.FileInfo, error)
}

func (r *lstatRenamer) Lstat(p string) (os.FileInfo, error) { return r.lstat(p) }

func TestRenameReplaceRechecksTarget(t *testing.T) {
	// exists=false 但目标刚被建出来：应走备份替换，不直接覆盖。
	r := &lstatRenamer{lstat: func(p string) (os.FileInfo, error) {
		if strings.HasSuffix(p, ".bak") {
			return nil, os.ErrNotExist
		}
		return fakeInfo{size: 1}, nil
	}}
	r.posixErr = errFake
	if err := renameReplace(r, "/d/new.tmp", "/d/dst", false); err != nil {
		t.Fatal(err)
	}
	if len(r.renamed) == 0 || !strings.HasPrefix(r.renamed[0], "/d/dst->/d/new.tmp.") {
		t.Fatalf("目标已存在应先移去备份: %v", r.renamed)
	}
	// exists=true 但目标已被删：直接改名，不走备份。
	r2 := &lstatRenamer{lstat: func(string) (os.FileInfo, error) {
		return nil, os.ErrNotExist
	}}
	r2.posixErr = errFake
	if err := renameReplace(r2, "/d/new.tmp", "/d/dst", true); err != nil {
		t.Fatal(err)
	}
	if len(r2.renamed) != 1 || r2.renamed[0] != "/d/new.tmp->/d/dst" {
		t.Fatalf("目标不存在应直接改名: %v", r2.renamed)
	}
	// Lstat 查不清（权限错误）：拒绝动手。
	r3 := &lstatRenamer{lstat: func(string) (os.FileInfo, error) {
		return nil, os.ErrPermission
	}}
	r3.posixErr = errFake
	if err := renameReplace(r3, "/d/new.tmp", "/d/dst", false); err == nil {
		t.Fatal("Lstat 查不清应拒绝替换")
	}
	if len(r3.renamed) != 0 {
		t.Fatalf("查不清时不应改名: %v", r3.renamed)
	}
}

// 6：先启动的慢列目录后完成，不能覆盖后启动 fresh 的缓存。
// 用 listFn 测试缝模拟：InMem 服务端同连接串行处理请求，
// 模拟不出 OpenSSH 上慢/快请求乱序完成。
func TestDirCacheSlowRequestDoesNotOverwriteFresh(t *testing.T) {
	c := newClient(nil)
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int64
	c.listFn = func(dir string) ([]Entry, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release // 慢请求手里是旧快照
			return []Entry{{Name: "old.txt"}}, nil
		}
		return []Entry{{Name: "new.txt"}, {Name: "old.txt"}}, nil
	}
	slowDone := make(chan []Entry, 1)
	go func() {
		entries, _ := c.List("/work")
		slowDone <- entries
	}()
	<-entered
	fresh, err := c.ListFresh("/work")
	if err != nil || len(fresh) != 2 {
		t.Fatalf("fresh 应列到 2 项: %v, %v", fresh, err)
	}
	close(release)
	if slow := <-slowDone; len(slow) != 1 {
		t.Fatalf("慢请求手里应是旧快照 1 项: %v", slow)
	}
	cached, ok := c.Cached("/work")
	if !ok || len(cached) != 2 {
		t.Fatalf("慢请求不应覆盖 fresh 缓存: %v, %v", cached, ok)
	}
}

// 9：readFile/writeFile 分块且每块 touch 活动。
func TestReadWriteScopeChunkedTouch(t *testing.T) {
	scope := &transferScope{ctx: context.Background(), stall: time.Minute}
	old := time.Now().Add(-time.Hour).UnixNano()
	scope.activity.Store(old)
	data := bytes.Repeat([]byte("abcd"), 200<<10) // 800KB，多块
	var buf bytes.Buffer
	var chunkSizes []int
	w := writerFunc(func(p []byte) (int, error) {
		chunkSizes = append(chunkSizes, len(p))
		return buf.Write(p)
	})
	if err := writeAllScope(scope, w, data); err != nil {
		t.Fatal(err)
	}
	if len(chunkSizes) < 3 {
		t.Fatalf("写应分块: %v", chunkSizes)
	}
	for _, n := range chunkSizes {
		if n > 256<<10 {
			t.Fatalf("单块过大: %d", n)
		}
	}
	if scope.activity.Load() <= old {
		t.Fatal("分块写应 touch 活动")
	}
	scope.activity.Store(old)
	got, err := readAllScope(scope, bytes.NewReader(data), int64(len(data)))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("分块读结果不对: %v", err)
	}
	if scope.activity.Load() <= old {
		t.Fatal("分块读应 touch 活动")
	}
	if _, err := readAllScope(scope, bytes.NewReader(data), 1024); err == nil {
		t.Fatal("超 limit 应报错")
	}
	// 集成：大文件 WriteFile/ReadFile 往返。
	c := memClient(t)
	if err := c.WriteFile("/big.bin", data); err != nil {
		t.Fatal(err)
	}
	back, err := c.ReadFile("/big.bin", int64(len(data)))
	if err != nil || !bytes.Equal(back, data) {
		t.Fatalf("大文件往返不对: %v", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// 17：Home 失败/空返回错误，不冒充。
type realPathLister struct {
	inner sftp.FileLister
	home  string
	err   error
}

func (l realPathLister) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	return l.inner.Filelist(r)
}
func (l realPathLister) RealPath(string) (string, error) { return l.home, l.err }

func homeClient(t *testing.T, home string, herr error) *Client {
	t.Helper()
	handlers := sftp.InMemHandler()
	handlers.FileList = realPathLister{handlers.FileList, home, herr}
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, handlers)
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

func TestHomeFailureReturnsError(t *testing.T) {
	if home, err := homeClient(t, "", errors.New("no home")).Home(); err == nil || home != "" {
		t.Fatalf("Home 失败应返回错误与空: %q, %v", home, err)
	}
	if home, err := homeClient(t, "", nil).Home(); err == nil || home != "" {
		t.Fatalf("Home 空串应算失败: %q, %v", home, err)
	}
	if home, err := homeClient(t, "/home/u", nil).Home(); err != nil || home != "/home/u" {
		t.Fatalf("Home 正常应返回路径: %q, %v", home, err)
	}
}

// 疑10：卡在 NewSession（sess 为 nil）超时立即返回，迟到结果排空。
func TestNewTimeoutSessionNeverOpens(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				// 永不读 chans：通道打开请求永不回复，NewSession 卡住。
				_, _, reqs, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				select {}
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
	defer conn.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := NewTimeout(conn, 300*time.Millisecond)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("NewSession 卡住应超时报错")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sess 为 nil 时超时应立即返回，不能无限等")
	}
}

// 2：下载 .part 是符号链接且删不掉时拒绝，不跟随写入目标。
func TestDownloadPartSymlinkRemoveFailureRefuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("符号链接语义在 unix 测")
	}
	c := memClient(t)
	if err := c.WriteFile("/f.bin", []byte("remote-data")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	os.WriteFile(victim, []byte("keep-me"), 0o600)
	local := filepath.Join(dir, "f.bin")
	if err := os.Symlink(victim, local+".part"); err != nil {
		t.Skip(err)
	}
	orig := removeLocalFile
	removeLocalFile = func(string) error { return os.ErrPermission }
	defer func() { removeLocalFile = orig }()
	if err := c.DownloadCtx(context.Background(), "/f.bin", local, nil, nil); err == nil {
		t.Fatal(".part 链接删不掉应拒绝下载")
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep-me" {
		t.Fatalf("链接目标被写入了: %q", got)
	}
}

// 疑6：下载 .part 硬链接重建，另一个名字的内容不动。
func TestDownloadPartHardLinkRebuilt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 跳过 nlink 检查")
	}
	c := memClient(t)
	data := []byte(strings.Repeat("remote-", 1000))
	if err := c.WriteFile("/f.bin", data); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	os.WriteFile(victim, []byte("keep-me"), 0o600)
	local := filepath.Join(dir, "f.bin")
	if err := os.Link(victim, local+".part"); err != nil {
		t.Skip(err)
	}
	if err := c.DownloadCtx(context.Background(), "/f.bin", local, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep-me" {
		t.Fatalf("硬链接另一名字被改了: %q", got)
	}
	if got, _ := os.ReadFile(local); !bytes.Equal(got, data) {
		t.Fatal("下载结果不对")
	}
}

// 疑6：上传 offset=0 先删 .part 再 O_EXCL，硬链接另一名字不动。
func TestUploadOffsetZeroRebuildsPart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("硬链接语义在 unix 测")
	}
	c := fsClient(t)
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	os.WriteFile(victim, []byte("keep-me"), 0o600)
	remote := filepath.Join(dir, "f.bin")
	if err := os.Link(victim, remote+".part"); err != nil {
		t.Skip(err)
	}
	local := filepath.Join(t.TempDir(), "f.bin")
	data := []byte(strings.Repeat("upload-", 1000))
	os.WriteFile(local, data, 0o600)
	if err := c.UploadCtx(context.Background(), local, remote, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep-me" {
		t.Fatalf("远程 .part 硬链接另一名字被截断了: %q", got)
	}
	if got, _ := os.ReadFile(remote); !bytes.Equal(got, data) {
		t.Fatal("上传结果不对")
	}
}

// 13：改名前 .part 大小校验，传输中被截断不改名覆盖。
func TestPartSizeCheckedBeforeRename(t *testing.T) {
	c := memClient(t)
	data := []byte(strings.Repeat("x", 100000))
	if err := c.WriteFile("/f.bin", data); err != nil {
		t.Fatal(err)
	}
	// 下载侧：进度回调里截断本地 .part。
	local := filepath.Join(t.TempDir(), "f.bin")
	var once sync.Once
	err := c.DownloadCtx(context.Background(), "/f.bin", local, func(done, total int64) {
		if done == total {
			once.Do(func() { os.Truncate(local+".part", 1) })
		}
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "大小不对") {
		t.Fatalf("下载 .part 被截断应报错不改名: %v", err)
	}
	if _, err := os.Lstat(local); !os.IsNotExist(err) {
		t.Error("大小不对时不应生成目标文件")
	}
	// 上传侧：进度回调里截断远程 .part，旧目标保持不变。
	if err := c.WriteFile("/g.bin", []byte("old-content")); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "g.bin")
	os.WriteFile(src, data, 0o600)
	once = sync.Once{}
	err = c.UploadCtx(context.Background(), src, "/g.bin", func(done, total int64) {
		if done == total {
			once.Do(func() { c.c.Truncate("/g.bin.part", 1) })
		}
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "大小不对") {
		t.Fatalf("上传 .part 被截断应报错不改名: %v", err)
	}
	if got, err := c.ReadFile("/g.bin", 1024); err != nil || string(got) != "old-content" {
		t.Fatalf("旧目标应保持不变: %q, %v", got, err)
	}
}

// 13：下载结束前缀比对，同大小同 mtime 内容被换也发现。
func TestDownloadEndPrefixCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mtime 恢复语义在 unix 测")
	}
	c := fsClient(t)
	dir := t.TempDir()
	remote := filepath.Join(dir, "f.bin")
	data := bytes.Repeat([]byte("a"), 100000)
	os.WriteFile(remote, data, 0o600)
	info, err := os.Stat(remote)
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "f.bin")
	var once sync.Once
	err = c.DownloadCtx(context.Background(), remote, local, func(done, total int64) {
		if done == total {
			once.Do(func() {
				os.WriteFile(remote, bytes.Repeat([]byte("b"), 100000), 0o600)
				os.Chtimes(remote, info.ModTime(), info.ModTime())
			})
		}
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "发生变化") {
		t.Fatalf("源前缀变化应报错: %v", err)
	}
	if _, err := os.Lstat(local); !os.IsNotExist(err) {
		t.Error("源变化时不应生成目标文件")
	}
}
