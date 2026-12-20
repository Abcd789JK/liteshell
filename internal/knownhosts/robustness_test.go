package knownhosts

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func compact(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

func TestUnknownEntriesPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts.json")
	raw := `{"a.example.com:22":"SHA256:aaa","b.example.com:22":{"fp":"SHA256:bbb","algo":"ed25519"},"_meta":{"version":2}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if got := s.Check("a.example.com:22", "SHA256:aaa"); got != Match {
		t.Fatalf("字符串条目应照常核对，got %v", got)
	}
	if got := s.Check("b.example.com:22", "SHA256:bbb"); got != Unknown {
		t.Fatalf("读不懂的条目不该当指纹用，got %v", got)
	}
	if err := s.Record("c.example.com:22", "SHA256:ccc"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if compact(got["b.example.com:22"]) != `{"fp":"SHA256:bbb","algo":"ed25519"}` ||
		compact(got["_meta"]) != `{"version":2}` ||
		compact(got["c.example.com:22"]) != `"SHA256:ccc"` {
		t.Errorf("未知条目丢了: %s", data)
	}
}

func TestLoadBrokenBacksUpAndRecordRefuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts.json")
	if err := os.WriteFile(path, []byte("{坏"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(path)
	if err := s.Load(); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	entries, _ := os.ReadDir(dir)
	var backups []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "known_hosts.json.broken-") {
			backups = append(backups, e.Name())
		}
	}
	if len(backups) != 1 {
		t.Fatalf("应有一份损坏备份，实际 %v", backups)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, backups[0])); string(data) != "{坏" {
		t.Errorf("备份内容不对: %s", data)
	}
	// 坏文件没修好前不许 Record 把它覆盖掉。
	if err := s.Record("a.example.com:22", "SHA256:aaa"); err == nil {
		t.Fatal("Load 失败后 Record 应拒绝")
	}
	if data, _ := os.ReadFile(path); string(data) != "{坏" {
		t.Error("原文件不能被覆盖")
	}
	// 反复 Load 相同坏内容不堆备份。
	if err := s.Load(); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	entries, _ = os.ReadDir(dir)
	count := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "known_hosts.json.broken-") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("相同内容不应重复备份，实际 %d 份", count)
	}
}

func TestLoadNullThenRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts.json")
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if err := s.Record("a.example.com:22", "SHA256:aaa"); err != nil {
		t.Fatal(err)
	}
	if got := s.Check("a.example.com:22", "SHA256:aaa"); got != Match {
		t.Fatalf("got %v", got)
	}
}

func TestRecordFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(blocker, "known_hosts.json")) // 父级是文件，写必然失败
	if err := s.Record("a.example.com:22", "SHA256:aaa"); err == nil {
		t.Fatal("写不进去应报错")
	}
	if got := s.Check("a.example.com:22", "SHA256:aaa"); got != Unknown {
		t.Errorf("落盘失败不该在内存里算已记录，got %v", got)
	}
}

func TestRecordAtomicFailureNoTmpLeft(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	s := New(path)
	if err := s.Record("a.example.com:22", "SHA256:aaa"); err == nil {
		t.Fatal("写到目录上应报错")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("失败后留了临时文件: %s", e.Name())
		}
	}
}

func TestConcurrentRecordKeepsAll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts.json")
	s := New(path)
	errs := make(chan error, 20)
	for i := range 20 {
		go func() {
			errs <- s.Record("host"+string(rune('a'+i))+".example.com:22", "SHA256:x")
		}()
	}
	for range 20 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	s2 := New(path)
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if got := s2.Check("host"+string(rune('a'+i))+".example.com:22", "SHA256:x"); got != Match {
			t.Errorf("并发 Record 丢了条目 %d: %v", i, got)
		}
	}
}
