package app

import (
	"archive/tar"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/files"
)

func TestPlainTarByMagic(t *testing.T) {
	// 普通 tar 但名字叫 .tar.gz：按魔数判，检查应通过且不带 z 解。
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	if err := tw.WriteHeader(&tar.Header{Name: "x.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("x"))
	tw.Close()
	f.Close()
	if gz, err := archiveIsGzip(p); err != nil || gz {
		t.Fatalf("普通 tar 魔数判定 gz=%v err=%v", gz, err)
	}
	if err := checkArchiveEntries(p); err != nil {
		t.Fatalf("普通 tar 检查应通过: %v", err)
	}
	// gzip 但名字叫 .tar。
	gzPath := makeArchive(t, []tar.Header{{Name: "x.txt", Typeflag: tar.TypeReg, Mode: 0o644}})
	plain := filepath.Join(t.TempDir(), "b.tar")
	data, _ := os.ReadFile(gzPath)
	os.WriteFile(plain, data, 0o600)
	if gz, err := archiveIsGzip(plain); err != nil || !gz {
		t.Fatalf("gzip 魔数判定 gz=%v err=%v", gz, err)
	}
	if err := checkArchiveEntries(plain); err != nil {
		t.Fatalf("改名 gzip 检查应通过: %v", err)
	}
}

func TestCrashLogSymlinkNotFollowed(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	os.WriteFile(target, []byte("原内容"), 0o600)
	link := filepath.Join(dir, "crash.log")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("建不了符号链接: %v", err)
	}
	f, err := openCrashLog(link)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("日志\n")
	f.Close()
	if data, _ := os.ReadFile(target); string(data) != "原内容" {
		t.Fatalf("不应跟随符号链接写目标，实得 %q", data)
	}
	if data, _ := os.ReadFile(link); string(data) != "日志\n" {
		t.Fatalf("日志应写进新普通文件，实得 %q", data)
	}
}

func TestChmodSpecialBitsVisible(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	tb := &tab{id: "t1"}
	a.openChmodIn(tb, files.Entry{Name: "app", Mode: files.ModeFromPerm(0o4755)}, "/root")
	if !a.chmodSpecial[0].Peek() || a.chmodSpecial[1].Peek() {
		t.Fatal("setuid 应显式勾选显示")
	}
	if got := a.chmodPerm(); got != 0o4755 {
		t.Fatalf("chmodPerm=%04o want 4755", got)
	}
	a.chmodBits[4].Set(true) // 组写
	if !a.chmodDanger() {
		t.Fatal("setuid+组写应警告")
	}
	a.chmodSpecial[0].Set(false)
	if got := a.chmodPerm(); got&0o4000 != 0 {
		t.Fatal("取消勾选应能清掉 setuid")
	}
}

func TestLucideInventoryMatchesCode(t *testing.T) {
	code, err := os.ReadFile("icons_lucide.go")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "THIRD_PARTY_LICENSES.md"))
	if err != nil {
		t.Fatal(err)
	}
	codeSet := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\t(icon[A-Z][A-Za-z0-9]*)\s+= lucideIcon`).FindAllSubmatch(code, -1) {
		codeSet[string(m[1])] = true
	}
	docSet := map[string]bool{}
	for _, m := range regexp.MustCompile("(?m)^\\| `(icon[A-Z][A-Za-z0-9]*)` \\|").FindAllSubmatch(doc, -1) {
		docSet[string(m[1])] = true
	}
	for name := range codeSet {
		if !docSet[name] {
			t.Errorf("图标 %s 没登记进 THIRD_PARTY_LICENSES.md", name)
		}
	}
	for name := range docSet {
		if !codeSet[name] {
			t.Errorf("许可清单里有不存在的图标 %s", name)
		}
	}
}
