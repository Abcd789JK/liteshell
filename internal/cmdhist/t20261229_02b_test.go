package cmdhist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLooksSensitiveNewForms(t *testing.T) {
	for _, c := range []string{
		"ssh-keygen -P passphrase=abc", "--passphrase abc",
		`curl -H "Cookie: session=abc" https://x`,
		"curl -H 'Authorization: Bearer abc'",
		"export SESSION_ID=abc", "jwt=abc.def.ghi",
		"redis-cli -a secret123 ping", "redis-cli --pass secret123",
		"docker login -p secret123 registry.example.com",
		"docker login --password=secret123",
	} {
		if !LooksSensitive(c) {
			t.Errorf("应判敏感: %q", c)
		}
	}
	for _, c := range []string{
		"docker run -p 8080:80 nginx",
		"tmux new-session -s work",
		"redis-cli ping",
	} {
		if LooksSensitive(c) {
			t.Errorf("不应判敏感: %q", c)
		}
	}
}

func TestAddCorruptDiskNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.json")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add("ls"); err != nil {
		t.Fatal(err)
	}
	// 磁盘被改坏（另一实例/手改）
	os.WriteFile(path, []byte("{broken"), 0o600)
	if err := s.Add("pwd"); err == nil {
		t.Fatal("磁盘坏了应报错")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{broken" {
		t.Fatalf("坏文件被覆盖: %q", data)
	}
	backups, _ := filepath.Glob(path + ".broken-*")
	if len(backups) == 0 {
		t.Fatal("应备份坏原文")
	}
	if len(s.pending) != 1 || s.pending[0] != "pwd" {
		t.Fatalf("pending = %v", s.pending)
	}
	// 修好后重复命令先 flush pending
	os.WriteFile(path, []byte(`{"commands":["ls"]}`), 0o600)
	if err := s.Add("pwd"); err != nil { // 与内存最后一条重复，但 pending 要落盘
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "pwd") || len(s.pending) != 0 {
		t.Fatalf("pending 未 flush: %s pending=%v", data, s.pending)
	}
}

func TestPendingCap(t *testing.T) {
	s := &Store{path: filepath.Join(t.TempDir(), "h.json"), broken: true}
	for i := 0; i < MaxEntries+50; i++ {
		s.appendPending("cmd")
	}
	if len(s.pending) != MaxEntries {
		t.Fatalf("pending 上限 = %d", len(s.pending))
	}
}
