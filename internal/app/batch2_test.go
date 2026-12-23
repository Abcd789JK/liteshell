package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/credstore"
)

// S17: credTxn Get 非 ErrNotFound 中止，rollback 返回错误。
func TestCredTxnGetErrorAborts(t *testing.T) {
	boom := errors.New("keyring down")
	txn, err := newCredTxnErr(func() (string, error) { return "", boom },
		func(string) error { return nil }, func() error { return nil })
	if err == nil {
		t.Fatal("Get 出错应中止事务")
	}
	_ = txn
	txn2, err := newCredTxnErr(func() (string, error) { return "", credstore.ErrNotFound },
		func(string) error { return nil }, func() error { return boom })
	if err != nil {
		t.Fatal(err)
	}
	if err := txn2.rollback(); err == nil {
		t.Fatal("rollback 失败应返回错误")
	}
}

// S18: 曾存在现消失算变化。
func TestChangedOnDiskDeleted(t *testing.T) {
	a := &app{}
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte("{}"), 0o600)
	stamp := stampOf(p)
	os.Remove(p)
	if !a.changedOnDisk(p, stamp) {
		t.Fatal("文件被外部删应算变化")
	}
}

// S8/S19: 生成包不含绝对链接/特殊文件，检查能拦；归档条目上限。
func TestTarLocalDirRejectsAbsLinkAndSpecial(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600)
	os.Symlink("/etc/passwd", filepath.Join(dir, "link"))
	archive, err := tarLocalDir(dir)
	if err == nil {
		os.Remove(archive)
		t.Fatal("绝对链接应拒绝打包")
	}
}

func TestCheckArchiveEntriesLimit(t *testing.T) {
	old := maxArchiveEntries
	defer func() { maxArchiveEntries = old }()
	dir := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(dir, 0o755)
	for _, n := range []string{"a", "b", "c"} {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600)
	}
	archive, err := tarLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(archive)
	maxArchiveEntries = 2
	if err := checkArchiveEntries(archive); err == nil || !strings.Contains(err.Error(), "太多") {
		t.Fatalf("超条目上限应报错，得 %v", err)
	}
}

// S12: readlink 输出解析 fail-closed。
func TestParseReadlinkPairFailClosed(t *testing.T) {
	if _, _, ok := parseReadlinkPair("/a\n"); ok {
		t.Fatal("一行应拒绝")
	}
	if _, _, ok := parseReadlinkPair("/a\n/b\n/c\n"); ok {
		t.Fatal("三行（路径含换行）应拒绝")
	}
	rs, rd, ok := parseReadlinkPair("/a\n/b\n")
	if !ok || rs != "/a" || rd != "/b" {
		t.Fatal(rs, rd, ok)
	}
}
