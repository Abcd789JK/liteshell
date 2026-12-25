package files

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestJoinParent(t *testing.T) {
	if got := Join("/root", "a.txt"); got != "/root/a.txt" {
		t.Errorf("Join = %q", got)
	}
	if got := Join("/", "etc"); got != "/etc" {
		t.Errorf("Join 根 = %q", got)
	}
	if got := Parent("/root/sub"); got != "/root" {
		t.Errorf("Parent = %q", got)
	}
	if got := Parent("/"); got != "/" {
		t.Errorf("Parent 根 = %q", got)
	}
	if got := Parent("/root/"); got != "/" {
		t.Errorf("Parent 带斜杠 = %q", got)
	}
}

func TestResolve(t *testing.T) {
	cases := []struct{ in, cur, home, want string }{
		{"/etc", "/root", "/root", "/etc"},
		{"sub", "/root", "/root", "/root/sub"},
		{"../etc", "/root/sub", "/root", "/root/etc"},
		{"~", "/etc", "/root", "/root"},
		{"~/sub", "/etc", "/root", "/root/sub"},
		{"", "/root", "/root", "/root"},
		{"/root//a/./b", "/", "/root", "/root/a/b"},
	}
	for _, c := range cases {
		if got := Resolve(c.in, c.cur, c.home); got != c.want {
			t.Errorf("Resolve(%q,%q) = %q, want %q", c.in, c.cur, got, c.want)
		}
	}
}

func TestSortEntries(t *testing.T) {
	entries := []Entry{
		{Name: "b.txt"}, {Name: "Zdir", IsDir: true},
		{Name: "a.txt"}, {Name: "adir", IsDir: true},
	}
	SortEntries(entries)
	want := []string{"adir", "Zdir", "a.txt", "b.txt"}
	for i, w := range want {
		if entries[i].Name != w {
			t.Errorf("第 %d 个 = %q, want %q", i, entries[i].Name, w)
		}
	}
}

func TestFormatSize(t *testing.T) {
	cases := map[int64]string{
		0: "0 B", 512: "512 B", 2048: "2.0 KB",
		5 * 1024 * 1024: "5.0 MB", 3 * 1024 * 1024 * 1024: "3.0 GB",
	}
	for n, want := range cases {
		if got := FormatSize(n); got != want {
			t.Errorf("FormatSize(%d) = %q, want %q", n, got, want)
		}
	}
}

// 内存 SFTP server 跑通上传/下载/建目录/重命名/删除。
func TestClientRoundTrip(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	defer c.Close()

	if err := c.Mkdir("/work"); err != nil {
		t.Fatal("Mkdir:", err)
	}
	local := filepath.Join(t.TempDir(), "hello.txt")
	os.WriteFile(local, []byte("hello sftp"), 0o600)
	var progress []int64
	if err := c.Upload(local, "/work/hello.txt", func(done, total int64) {
		progress = append(progress, done)
		if total != 10 {
			t.Errorf("total = %d", total)
		}
	}); err != nil {
		t.Fatal("Upload:", err)
	}
	if len(progress) == 0 || progress[len(progress)-1] != 10 {
		t.Errorf("进度不对: %v", progress)
	}
	entries, err := c.List("/work")
	if err != nil || len(entries) != 1 || entries[0].Name != "hello.txt" || entries[0].Size != 10 {
		t.Fatalf("List = %+v, %v", entries, err)
	}
	if err := c.Rename("/work/hello.txt", "/work/hi.txt"); err != nil {
		t.Fatal("Rename:", err)
	}
	back := filepath.Join(t.TempDir(), "back.txt")
	if err := c.Download("/work/hi.txt", back, nil); err != nil {
		t.Fatal("Download:", err)
	}
	if data, _ := os.ReadFile(back); string(data) != "hello sftp" {
		t.Errorf("下载内容 = %q", data)
	}
	if !c.Exists("/work/hi.txt") || c.Exists("/work/nope") {
		t.Error("Exists 判断不对")
	}
	if err := c.RemoveAll("/work"); err != nil {
		t.Fatal("RemoveAll:", err)
	}
	if c.Exists("/work") {
		t.Error("删完还在")
	}
}

func TestFullPath(t *testing.T) {
	if got := FullPath("/root", "a.txt"); got != "/root/a.txt" {
		t.Errorf("FullPath = %q", got)
	}
	if got := FullPath("/", "etc"); got != "/etc" {
		t.Errorf("FullPath 根 = %q", got)
	}
	if got := FullPath("/root/", "sub"); got != "/root/sub" {
		t.Errorf("FullPath 带斜杠 = %q", got)
	}
}

func TestLocalTarget(t *testing.T) {
	// 递归下载：远程 /root/work/sub/a.txt 落到本地目标目录 work/sub/a.txt。
	got := LocalTarget("/home/u/dl", "/root/work", "/root/work/sub/a.txt")
	want := filepath.Join("/home/u/dl", "work", "sub", "a.txt")
	if got != want {
		t.Errorf("LocalTarget = %q, want %q", got, want)
	}
	if got := LocalTarget("/home/u/dl", "/root/work", "/root/work"); got != filepath.Join("/home/u/dl", "work") {
		t.Errorf("LocalTarget 根 = %q", got)
	}
}

func TestRemoteTarget(t *testing.T) {
	got := RemoteTarget("/root", "/home/u/work", filepath.Join("/home/u/work", "sub", "a.txt"))
	if got != "/root/work/sub/a.txt" {
		t.Errorf("RemoteTarget = %q", got)
	}
}

// 递归下载/上传整个目录，新建空文件。
func TestDirRoundTrip(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	defer c.Close()

	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "work", "sub"), 0o755)
	os.WriteFile(filepath.Join(src, "work", "a.txt"), []byte("aaa"), 0o600)
	os.WriteFile(filepath.Join(src, "work", "sub", "b.txt"), []byte("bbbbb"), 0o600)
	os.MkdirAll(filepath.Join(src, "work", "empty"), 0o755)

	var names []string
	var lastDone, lastTotal int64
	if err := c.UploadDir(filepath.Join(src, "work"), "/root", func(name string, done, total int64) {
		names = append(names, name)
		lastDone, lastTotal = done, total
	}); err != nil {
		t.Fatal("UploadDir:", err)
	}
	if lastTotal != 8 || lastDone != 8 {
		t.Errorf("上传进度总量 = %d/%d, want 8/8", lastDone, lastTotal)
	}
	if !c.Exists("/root/work/sub/b.txt") || !c.Exists("/root/work/empty") {
		t.Error("远程结构不对")
	}

	dst := t.TempDir()
	if err := c.DownloadDir("/root/work", dst, func(name string, done, total int64) {
		lastDone, lastTotal = done, total
	}); err != nil {
		t.Fatal("DownloadDir:", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "work", "sub", "b.txt")); string(data) != "bbbbb" {
		t.Errorf("下载内容 = %q", data)
	}
	if info, err := os.Stat(filepath.Join(dst, "work", "empty")); err != nil || !info.IsDir() {
		t.Error("空目录没下下来")
	}
	if lastDone != 8 || lastTotal != 8 {
		t.Errorf("下载进度总量 = %d/%d, want 8/8", lastDone, lastTotal)
	}

	if err := c.CreateFile("/root/work/new.txt"); err != nil {
		t.Fatal("CreateFile:", err)
	}
	if entries, _ := c.List("/root/work"); len(entries) == 0 {
		t.Error("新建文件不在列表里")
	}
	if err := c.CreateFile("/root/work/new.txt"); err == nil {
		t.Error("同名新建应报错")
	}
}

func TestHistory(t *testing.T) {
	var h History
	if h.CanBack() || h.CanForward() {
		t.Error("空历史不该能后退/前进")
	}
	h.Push("/root")
	h.Push("/etc")
	h.Push("/etc") // 与当前相同不重复记
	h.Push("/var/log")
	if !h.CanBack() || h.CanForward() {
		t.Error("推完应能后退不能前进")
	}
	if dir, ok := h.Back(); !ok || dir != "/etc" {
		t.Errorf("Back = %q,%v", dir, ok)
	}
	if dir, ok := h.Back(); !ok || dir != "/root" {
		t.Errorf("Back2 = %q,%v", dir, ok)
	}
	if _, ok := h.Back(); ok {
		t.Error("到底不该再后退")
	}
	if dir, ok := h.Forward(); !ok || dir != "/etc" {
		t.Errorf("Forward = %q,%v", dir, ok)
	}
	// 后退后跳新目录，前进栈截断
	h.Push("/home")
	if h.CanForward() {
		t.Error("新跳转后不该能前进")
	}
	if dir, ok := h.Back(); !ok || dir != "/etc" {
		t.Errorf("截断后 Back = %q,%v", dir, ok)
	}
	if dir, ok := h.Forward(); !ok || dir != "/home" {
		t.Errorf("截断后 Forward = %q,%v", dir, ok)
	}
	if dir, ok := h.BackTarget(); !ok || dir != "/etc" {
		t.Errorf("BackTarget = %q,%v", dir, ok)
	}
	if dir, ok := h.BackTarget(); !ok || dir != "/etc" {
		t.Errorf("BackTarget 不该移动指针 = %q,%v", dir, ok)
	}
}

func TestFilterEntries(t *testing.T) {
	entries := []Entry{{Name: "Nginx.conf"}, {Name: "app.log"}, {Name: "nginx", IsDir: true}}
	if got := FilterEntries(entries, ""); len(got) != 3 {
		t.Errorf("空过滤 = %d 项", len(got))
	}
	got := FilterEntries(entries, "NGINX")
	if len(got) != 2 || got[0].Name != "Nginx.conf" || got[1].Name != "nginx" {
		t.Errorf("过滤结果 = %+v", got)
	}
	if got := FilterEntries(entries, "不存在"); len(got) != 0 {
		t.Errorf("无匹配 = %d 项", len(got))
	}
	if got := FilterEntries(entries, "  log "); len(got) != 1 {
		t.Errorf("带空格过滤 = %d 项", len(got))
	}
}

func TestSortBy(t *testing.T) {
	t1 := time.Unix(100, 0)
	t2 := time.Unix(200, 0)
	entries := []Entry{
		{Name: "b.txt", Size: 30, ModTime: t1},
		{Name: "zdir", IsDir: true, Size: 0, ModTime: t2},
		{Name: "a.txt", Size: 10, ModTime: t2},
		{Name: "adir", IsDir: true, Size: 0, ModTime: t1},
	}
	names := func() []string {
		var out []string
		for _, e := range entries {
			out = append(out, e.Name)
		}
		return out
	}
	SortBy(entries, SortSize, false)
	if got := names(); got[0] != "adir" || got[2] != "a.txt" || got[3] != "b.txt" {
		t.Errorf("按大小升序 = %v", got)
	}
	SortBy(entries, SortSize, true)
	if got := names(); got[0] != "adir" && got[0] != "zdir" {
		t.Errorf("降序目录仍应在前 = %v", got)
	}
	if got := names(); got[2] != "b.txt" || got[3] != "a.txt" {
		t.Errorf("按大小降序 = %v", got)
	}
	SortBy(entries, SortTime, true)
	if got := names(); got[0] != "zdir" || got[2] != "a.txt" {
		t.Errorf("按时间降序 = %v", got)
	}
	SortBy(entries, SortName, true)
	if got := names(); got[0] != "zdir" || got[1] != "adir" || got[2] != "b.txt" {
		t.Errorf("按名降序 = %v", got)
	}
}

func TestFormatMode(t *testing.T) {
	cases := []struct {
		mode os.FileMode
		want string
	}{
		{os.ModeDir | 0o755, "drwxr-xr-x"},
		{0o644, "-rw-r--r--"},
		{0o600, "-rw-------"},
		{os.ModeSymlink | 0o777, "lrwxrwxrwx"},
		{os.ModeSetuid | 0o755, "-rwsr-xr-x"},
		{os.ModeDir | os.ModeSticky | 0o777, "drwxrwxrwt"},
		{os.ModeSetuid | 0o644, "-rwSr--r--"},
	}
	for _, c := range cases {
		if got := FormatMode(c.mode); got != c.want {
			t.Errorf("FormatMode(%v) = %q, want %q", c.mode, got, c.want)
		}
	}
}

// 远程名含反斜杠：递归下载落点必须留在本地目标目录内。
func TestLocalTargetBackslashName(t *testing.T) {
	got := LocalTarget("/home/u/dl", "/root/work", `/root/work/..\..\evil.txt`)
	base := filepath.Join("/home/u/dl", "work")
	rel, err := filepath.Rel(base, got)
	if err != nil || rel == ".." || len(rel) > 3 && rel[:3] == ".."+string(filepath.Separator) {
		t.Errorf("LocalTarget 穿越到目录外: %q", got)
	}
	if filepath.Dir(got) != base {
		t.Errorf("LocalTarget = %q, 应直接落在 %q 下", got, base)
	}
}

func TestSafeLocalName(t *testing.T) {
	cases := map[string]string{
		`..\..\evil.txt`:  ".._.._evil.txt",
		"a/b.txt":         "a_b.txt",
		`a:b*c?d"e<f>g|h`: "a_b_c_d_e_f_g_h",
		"CON":             "_CON",
		"nul.txt":         "_nul.txt",
		"com1.log":        "_com1.log",
		"name. ":          "name",
		"..":              "_",
		"":                "_",
		"正常 文件.txt":       "正常 文件.txt",
		"a&calc&b.txt":    "a_calc_b.txt",
		"a^b%c.txt":       "a_b_c.txt",
	}
	for in, want := range cases {
		if got := SafeLocalName(in); got != want {
			t.Errorf("SafeLocalName(%q) = %q, want %q", in, got, want)
		}
	}
	dl := filepath.Join(t.TempDir(), "dl")
	if got := LocalJoin(dl, `..\..\evil.txt`); filepath.Dir(got) != dl {
		t.Errorf("LocalJoin 穿越: %q", got)
	}
}

// 删指向目录的符号链接只能删链接本身，不能递归删目标目录内容。
func TestRemoveAllSymlinkKeepsTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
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
	if err := c.RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("链接应已删除, Lstat err = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(target, "keep.txt"))
	if err != nil || string(data) != "keep" {
		t.Errorf("目标目录内容被误删: %q, %v", data, err)
	}
	// 真实目录仍可递归删除。
	if err := c.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("真实目录应已删除, Stat err = %v", err)
	}
}

// startStallSSH 起一个假 SSH 服务端：serve 为真时真跑 SFTP，
// 否则收到 subsystem 请求永不回复（服务器假死），通道被关时通知。
func startStallSSH(t *testing.T, serve bool) (addr string, chanClosed chan struct{}) {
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
	chanClosed = make(chan struct{}, 1)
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
							if !serve {
								continue // 永不回复，模拟假死
							}
							req.Reply(true, nil)
							srv := sftp.NewRequestServer(ch, sftp.InMemHandler())
							srv.Serve()
							return
						}
						select {
						case chanClosed <- struct{}{}:
						default:
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String(), chanClosed
}

func dialStallSSH(t *testing.T, addr string) *ssh.Client {
	t.Helper()
	conn, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "root",
		Auth:            []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// 服务器假死（subsystem 永不回复）时超时关通道真打断，
// 不是放弃等待：函数返回且服务端看到通道关闭。
func TestNewTimeoutStalledSubsystem(t *testing.T) {
	addr, chanClosed := startStallSSH(t, false)
	conn := dialStallSSH(t, addr)
	start := time.Now()
	c, _, err := NewTimeout(conn, 300*time.Millisecond)
	if err == nil || c != nil {
		t.Fatalf("假死应超时报错，got client=%v err=%v", c, err)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("超时返回太慢：%v", el)
	}
	select {
	case <-chanClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("超时应关掉 session 通道，服务端没看到关闭")
	}
}

func TestNewTimeoutSuccess(t *testing.T) {
	addr, _ := startStallSSH(t, true)
	conn := dialStallSSH(t, addr)
	c, home, err := NewTimeout(conn, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if home == "" {
		t.Fatal("home 不应为空")
	}
	if err := c.Mkdir("/work"); err != nil {
		t.Fatal("Mkdir:", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal("Close:", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal("重复 Close 应安全:", err)
	}
}
