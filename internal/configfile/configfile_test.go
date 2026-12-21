package configfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type sample struct {
	Name string `json:"name"`
	Port int    `json:"port,omitempty"`
	Skip string `json:"-"`
	ext  Extra
}

func (s *sample) UnmarshalJSON(data []byte) error {
	type alias sample
	ext, err := Decode(data, (*alias)(s))
	s.ext = ext
	return err
}

func (s sample) MarshalJSON() ([]byte, error) {
	type alias sample
	return Encode((*alias)(&s), s.ext)
}

func TestExtraRoundTrip(t *testing.T) {
	var s sample
	raw := `{"name":"hk","future":{"big":123456789012345678901234567890},"tags":["a"]}`
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	s.Name = "hk2"
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["name"]) != `"hk2"` || string(got["tags"]) != `["a"]` ||
		!strings.Contains(string(got["future"]), "123456789012345678901234567890") {
		t.Errorf("未知字段没原样保留: %s", out)
	}
}

func TestExtraKnownFieldWins(t *testing.T) {
	// 已知字段被改成零值省略时，旧的未知副本不能把它复活。
	s := sample{Name: "hk", ext: Extra(`{"port":2222,"future":1}`)}
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "2222") || !strings.Contains(string(out), `"future":1`) {
		t.Errorf("已知字段应以结构体为准: %s", out)
	}
}

func TestExtraStrip(t *testing.T) {
	e := Extra(`{"password":"x","Password":"y","future":1}`)
	if got := string(e.Strip("password")); got != `{"future":1}` {
		t.Errorf("Strip = %s", got)
	}
	if got := Extra("").Strip("password"); got != "" {
		t.Errorf("空 Extra Strip = %q", got)
	}
}

func TestDecodeRejectsNonObject(t *testing.T) {
	var s sample
	if err := json.Unmarshal([]byte(`"nope"`), &s); err == nil {
		t.Error("非对象应报错")
	}
	if err := json.Unmarshal([]byte(`{"port":"x"}`), &s); err == nil {
		t.Error("字段类型不对 应报错")
	}
}

func TestWriteAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	if err := WriteAtomic(path, []byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, []byte("two\n")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "two\n" {
		t.Errorf("内容 = %q", data)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("权限应 0600，实际 %v", info.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("不应留临时文件: %v", entries)
	}
}

func TestWriteAtomicFailureKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, []byte("x")); err == nil {
		t.Fatal("写到目录上应报错")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Errorf("失败后不应留临时文件: %v", entries)
	}
}

func TestBackupBrokenNamingDedupCollision(t *testing.T) {
	old := now
	now = func() time.Time { return time.Date(2026, 12, 19, 20, 40, 6, 0, time.Local) }
	defer func() { now = old }()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	backup, err := BackupBroken(path, []byte("{bad"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(backup) != "config.json.broken-20261219-204006" {
		t.Errorf("备份名 = %s", backup)
	}
	again, err := BackupBroken(path, []byte("{bad"))
	if err != nil || again != backup {
		t.Errorf("相同内容应复用已有备份: %s %v", again, err)
	}
	other, err := BackupBroken(path, []byte("{worse"))
	if err != nil || other == backup {
		t.Fatalf("同秒不同内容应另起一份: %s %v", other, err)
	}
	if data, _ := os.ReadFile(other); string(data) != "{worse" {
		t.Errorf("第二份备份内容 = %s", data)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(backup); info.Mode().Perm() != 0o600 {
			t.Errorf("备份权限应 0600，实际 %v", info.Mode().Perm())
		}
	}
}

func TestWriteAtomicConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	errs := make(chan error, 10)
	for i := range 10 {
		go func() { errs <- WriteAtomic(path, []byte(strings.Repeat("x", i+1))) }()
	}
	for range 10 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 1 || len(data) > 10 || strings.Trim(string(data), "x") != "" {
		t.Errorf("并发写后文件应是某一份完整内容: %q %v", data, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("不应留临时文件: %v", entries)
	}
}

func TestStripRecursive(t *testing.T) {
	e := Extra(`{"auth":{"password":"x","user":"u"},"list":[{"token":"y"}],"keep":1}`)
	out := string(e.Strip("password", "token"))
	if strings.Contains(out, "password") || strings.Contains(out, "token") ||
		!strings.Contains(out, `"user":"u"`) || !strings.Contains(out, `"keep":1`) {
		t.Fatalf("Strip 递归失败: %s", out)
	}
}
