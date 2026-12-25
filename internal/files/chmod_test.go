package files

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pkg/sftp"
)

func TestPermBitsRoundTrip(t *testing.T) {
	for _, p := range []uint32{0o755, 0o644, 0o4755, 0o2755, 0o1755, 0o7777, 0o000, 0o600} {
		if got := PermBits(ModeFromPerm(p)); got != p {
			t.Errorf("PermBits(ModeFromPerm(%04o)) = %04o", p, got)
		}
	}
	if got := PermBits(os.ModeDir | 0o755 | os.ModeSetuid); got != 0o4755 {
		t.Errorf("PermBits setuid = %04o", got)
	}
	if got := FormatOctal(0o755); got != "755" {
		t.Errorf("FormatOctal = %q", got)
	}
	if got := FormatOctal(0o4755); got != "4755" {
		t.Errorf("FormatOctal 特殊位 = %q", got)
	}
	for s, want := range map[string]uint32{"755": 0o755, "0644": 0o644, "4755": 0o4755, " 700 ": 0o700} {
		got, err := ParseOctal(s)
		if err != nil || got != want {
			t.Errorf("ParseOctal(%q) = %04o, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "75", "888", "12345", "abc", "-755"} {
		if _, err := ParseOctal(s); err == nil {
			t.Errorf("ParseOctal(%q) 应报错", s)
		}
	}
}

// 真实文件系统 SFTP server（内存 handler 权限固定、目录 Setstat 失败，
// 验不了 chmod）：单改、递归改、计数、特殊位保留、符号链接不跟进。
func TestChmodRecursive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 无 POSIX 权限位，远程 chmod 语义在 Linux 测")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(filepath.Join(work, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(work, "sub", "b.txt"), []byte("b"), 0o644)
	outside := filepath.Join(root, "outside.txt")
	os.WriteFile(outside, []byte("x"), 0o644)
	os.Chmod(outside, 0o644) // 绕开 umask
	os.Symlink(outside, filepath.Join(work, "link.txt"))

	clientConn, serverConn := net.Pipe()
	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	defer c.Close()

	if n, err := c.CountRecursive(work); err != nil || n != 5 {
		t.Fatalf("CountRecursive = %d, %v, want 5", n, err)
	}
	if n, err := c.ChmodRecursive(work, 0o750); err != nil || n != 4 { // 实际改动数，链接跳过不计
		t.Fatalf("ChmodRecursive = %d, %v", n, err)
	}
	for _, p := range []string{work, filepath.Join(work, "sub"),
		filepath.Join(work, "a.txt"), filepath.Join(work, "sub", "b.txt")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := PermBits(info.Mode()); got != 0o750 {
			t.Errorf("%s 权限 = %04o, want 0750", p, got)
		}
	}
	// 符号链接目标没被递归改到。
	if info, _ := os.Stat(outside); PermBits(info.Mode()) != 0o644 {
		t.Errorf("链接目标权限被改了: %04o", PermBits(info.Mode()))
	}
	// 单改带特殊位。
	if err := c.Chmod(filepath.Join(work, "a.txt"), 0o4755); err != nil {
		t.Fatal("Chmod:", err)
	}
	if info, _ := os.Stat(filepath.Join(work, "a.txt")); PermBits(info.Mode()) != 0o4755 {
		t.Errorf("a.txt 权限 = %04o, want 4755", PermBits(info.Mode()))
	}
	// 递归只套 rwx 位：a.txt 原有 setuid 保留，其余项不带特殊位。
	if _, err := c.ChmodRecursive(work, 0o700); err != nil {
		t.Fatal("ChmodRecursive:", err)
	}
	if info, _ := os.Stat(filepath.Join(work, "a.txt")); PermBits(info.Mode()) != 0o4700 {
		t.Errorf("a.txt 权限 = %04o, want 4700（setuid 保留）", PermBits(info.Mode()))
	}
	if info, _ := os.Stat(filepath.Join(work, "sub", "b.txt")); PermBits(info.Mode()) != 0o700 {
		t.Errorf("b.txt 权限 = %04o, want 0700", PermBits(info.Mode()))
	}
	// 不存在的路径递归应报错。
	if _, err := c.ChmodRecursive(filepath.Join(root, "nope"), 0o755); err == nil {
		t.Error("不存在目录递归应报错")
	}
}
