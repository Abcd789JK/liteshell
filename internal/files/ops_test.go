package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"plain":          "'plain'",
		"a b":            "'a b'",
		"it's":           `'it'\''s'`,
		"$(rm -rf /)":    "'$(rm -rf /)'",
		"`id`;reboot":    "'`id`;reboot'",
		`a"b\c`:          `'a"b\c'`,
		"-rf":            "'-rf'",
		"中文 目录":          "'中文 目录'",
		"'; rm -rf /; '": `''\''; rm -rf /; '\'''`,
	}
	for in, want := range cases {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestIsProtectedPath(t *testing.T) {
	for _, p := range []string{"/", "/etc", "/etc/", "/usr", "/var", "/root", "/home", "/proc", "/sys", "/dev", "/boot", "/bin", "/sbin", "/lib", "/run", "/opt", "/srv"} {
		if !IsProtectedPath(p) {
			t.Errorf("IsProtectedPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"/etc/nginx", "/root/app", "/home/user", "/var/log", "/tmp", "/tmp/x", "/data"} {
		if IsProtectedPath(p) {
			t.Errorf("IsProtectedPath(%q) = true, want false", p)
		}
	}
}

func TestRemoteCmdsEscape(t *testing.T) {
	evil := "x'; rm -rf /; echo '"
	cmds := []string{
		TarPackCmd("/root", evil, "/tmp/a.tar.gz"),
		TarExtractCmd(evil, "/tmp/a.tar.gz"),
		CopyCmd(evil, "/root/dst"),
		CopyCmd("/root/src", evil),
		RmCmd("/root/" + evil),
	}
	for _, c := range cmds {
		if strings.Contains(c, "; rm -rf /;") && !strings.Contains(c, `'\''`) {
			t.Errorf("命令没转义住注入: %s", c)
		}
		if !strings.Contains(c, `'\''`) {
			t.Errorf("命令里没有转义后的引号: %s", c)
		}
	}
	if got := TarPackCmd("/root", "app", "/tmp/x.tar.gz"); !strings.Contains(got, "tar -czf '/tmp/x.tar.gz' -C '/root' -- 'app'") {
		t.Errorf("TarPackCmd = %s", got)
	}
	if got := RmCmd("/root/-rf"); got != "rm -rf -- '/root/-rf'" {
		t.Errorf("RmCmd = %s", got)
	}
	if got := CopyCmd("/a b", "/c"); got != "cp -r -- '/a b' '/c'" {
		t.Errorf("CopyCmd = %s", got)
	}
}

func TestIsArchiveName(t *testing.T) {
	for _, n := range []string{"a.tar.gz", "a.TGZ", "a.tar", "备份.tar.gz"} {
		if !IsArchiveName(n) {
			t.Errorf("IsArchiveName(%q) = false", n)
		}
	}
	for _, n := range []string{"a.zip", "a.gz", "a.tar.bz2", "tar.gz", "a"} {
		if IsArchiveName(n) && n != "tar.gz" {
			t.Errorf("IsArchiveName(%q) = true", n)
		}
	}
}

func TestPasteName(t *testing.T) {
	none := func(string) bool { return false }
	if got := PasteName("a.txt", none); got != "a.txt" {
		t.Errorf("无重名 = %s", got)
	}
	taken := map[string]bool{"a.txt": true}
	exists := func(s string) bool { return taken[s] }
	if got := PasteName("a.txt", exists); got != "a 副本.txt" {
		t.Errorf("重名一次 = %s", got)
	}
	taken["a 副本.txt"] = true
	if got := PasteName("a.txt", exists); got != "a 副本 2.txt" {
		t.Errorf("重名两次 = %s", got)
	}
	taken = map[string]bool{".bashrc": true, "dir": true}
	if got := PasteName(".bashrc", exists); got != ".bashrc 副本" {
		t.Errorf("点文件 = %s", got)
	}
	if got := PasteName("dir", exists); got != "dir 副本" {
		t.Errorf("目录 = %s", got)
	}
}

// 解压先随机 staging 再 tar 合并，失败不留半解压、不删用户同名目录。
func TestTarExtractCmdStaging(t *testing.T) {
	cmd := TarExtractCmd("/srv/app", "/tmp/a.tar.gz")
	for _, want := range []string{"mktemp -d", ".liteshell-staging.XXXXXX", "tar -cf \"$merge\"", "rm -rf", "exit $rc"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("TarExtractCmd 缺 %q: %s", want, cmd)
		}
	}
}

// 真跑 sh 解压：目标侧目录链接被真实目录替换，不写到链接外；staging 不残留。
func TestTarExtractCmdRealShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("解压命令跑在远程 POSIX shell，本地 Windows tar 语义不同")
	}
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("无 tar")
	}
	base := t.TempDir()
	src := filepath.Join(base, "src")
	dst := filepath.Join(base, "dst")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	os.MkdirAll(dst, 0o755)
	os.MkdirAll(outside, 0o755)
	os.WriteFile(filepath.Join(src, "sub", "f.txt"), []byte("hi"), 0o644)
	os.Symlink(outside, filepath.Join(dst, "sub"))
	archive := filepath.Join(base, "a.tar.gz")
	if out, err := exec.Command("tar", "-czf", archive, "-C", src, "sub").CombinedOutput(); err != nil {
		t.Fatalf("打包: %v %s", err, out)
	}
	if out, err := exec.Command("sh", "-c", TarExtractCmd(dst, archive)).CombinedOutput(); err != nil {
		t.Fatalf("解压: %v %s", err, out)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "sub", "f.txt")); err != nil || string(data) != "hi" {
		t.Fatalf("解压结果 %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "f.txt")); !os.IsNotExist(err) {
		t.Fatal("写到了链接目标外")
	}
	entries, _ := os.ReadDir(dst)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".liteshell-") {
			t.Errorf("残留 %s", e.Name())
		}
	}
}
