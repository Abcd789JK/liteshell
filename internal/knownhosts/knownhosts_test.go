package knownhosts

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestCheckUnknownMatchMismatch(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "known_hosts.json"))
	if got := s.Check("example.com:22", "SHA256:aaa"); got != Unknown {
		t.Fatalf("got %v", got)
	}
	if err := s.Record("example.com:22", "SHA256:aaa"); err != nil {
		t.Fatal(err)
	}
	if got := s.Check("example.com:22", "SHA256:aaa"); got != Match {
		t.Fatalf("got %v", got)
	}
	if got := s.Check("example.com:22", "SHA256:bbb"); got != Mismatch {
		t.Fatalf("got %v", got)
	}
	// 不同端口是不同主机条目。
	if got := s.Check("example.com:2222", "SHA256:aaa"); got != Unknown {
		t.Fatalf("got %v", got)
	}
}

func TestRecordPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "known_hosts.json")
	s := New(path)
	if err := s.Record("example.com:22", "SHA256:aaa"); err != nil {
		t.Fatal(err)
	}
	s2 := New(path)
	if err := s2.Load(); err != nil {
		t.Fatal(err)
	}
	if got := s2.Check("example.com:22", "SHA256:aaa"); got != Match {
		t.Fatalf("got %v", got)
	}
}

func TestVerifyFirstConnectConfirm(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "known_hosts.json"))
	asked := ""
	confirm := func(hostport, fingerprint string) bool {
		asked = hostport + " " + fingerprint
		return true
	}
	if err := s.Verify("example.com:22", "SHA256:aaa", confirm); err != nil {
		t.Fatal(err)
	}
	if asked != "example.com:22 SHA256:aaa" {
		t.Fatalf("asked=%q", asked)
	}
	// 第二次同指纹不再问。
	confirm = func(string, string) bool { t.Fatal("不该再问"); return false }
	if err := s.Verify("example.com:22", "SHA256:aaa", confirm); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyFirstConnectReject(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "known_hosts.json"))
	err := s.Verify("example.com:22", "SHA256:aaa", func(string, string) bool { return false })
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("err=%v", err)
	}
	if got := s.Check("example.com:22", "SHA256:aaa"); got != Unknown {
		t.Fatalf("拒绝后不应记录: %v", got)
	}
}

func TestVerifyMismatchAlwaysRejects(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "known_hosts.json"))
	if err := s.Record("example.com:22", "SHA256:aaa"); err != nil {
		t.Fatal(err)
	}
	err := s.Verify("example.com:22", "SHA256:bbb", func(string, string) bool {
		t.Fatal("Verify 本身不该问，更新确认交上层弹窗")
		return true
	})
	if !errors.Is(err, ErrMismatch) {
		t.Fatalf("err=%v", err)
	}
}
