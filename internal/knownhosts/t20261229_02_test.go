package knownhosts

import (
	"os"
	"path/filepath"
	"testing"
)

// 中1回归：文件外部损坏后 Verify 不得靠内存旧指纹放行。
func TestVerifyRejectsAfterExternalCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts.json")
	if err := os.WriteFile(path, []byte(`{"h:22":"FP1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify("h:22", "FP1", func(string, string) bool { return false }); err != nil {
		t.Fatalf("损坏前应放行: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify("h:22", "FP1", func(string, string) bool { return true }); err == nil {
		t.Fatal("文件损坏后 Verify 仍放行旧指纹")
	}
	if got := s.Check("h:22", "FP1"); got == Match {
		t.Fatal("损坏后内存旧指纹未清除")
	}
	// 修好文件后可重新 Load 放行
	if err := os.WriteFile(path, []byte(`{"h:22":"FP1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify("h:22", "FP1", func(string, string) bool { return false }); err != nil {
		t.Fatalf("修好后应放行: %v", err)
	}
}
