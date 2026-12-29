package configfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStealStaleLockAndKeepFresh(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "c.json.lock")
	if err := os.WriteFile(lock, []byte("oldtoken"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	os.Chtimes(lock, old, old)
	if !stealStaleLock(lock) {
		t.Fatal("陈旧锁应夺取成功")
	}
	if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("夺取后锁位应空: %v", err)
	}
	// 新锁不夺
	os.WriteFile(lock, []byte("newtoken"), 0o600)
	if stealStaleLock(lock) {
		t.Fatal("新锁不应被夺")
	}
	if data, _ := os.ReadFile(lock); string(data) != "newtoken" {
		t.Fatalf("新锁被动了: %q", data)
	}
	// 解锁只删自己的
	removeLockIfToken(lock, "othertoken")
	if data, _ := os.ReadFile(lock); string(data) != "newtoken" {
		t.Fatalf("误删别人的锁: %q", data)
	}
	removeLockIfToken(lock, "newtoken")
	if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("自己的锁应删掉")
	}
}

func TestWriteAtomicIfAbsentAndStripContains(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	if err := WriteAtomicIfAbsent(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomicIfAbsent(path, []byte("two")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("已存在应 ErrExist: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "one" {
		t.Fatalf("被覆盖: %q", data)
	}
	e := Extra(`{"myPassword":"x","aws_secret_access_key":"y","nested":{"private-key":"z","keep":1},"keep":2}`)
	got := e.StripContains("password", "secret", "privateKey")
	if string(got) != `{"keep":2,"nested":{"keep":1}}` {
		t.Fatalf("StripContains = %s", got)
	}
}
