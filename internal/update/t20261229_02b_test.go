package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadVerifyBeforeRename(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			sum := sha256.Sum256([]byte("other"))
			w.Write([]byte(hex.EncodeToString(sum[:]) + "  x.zip\n"))
			return
		}
		w.Write([]byte("real"))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	dir := t.TempDir()
	dst := filepath.Join(dir, "x.zip")
	os.WriteFile(dst, []byte("old-good"), 0o600)
	if _, err := Download(context.Background(), srv.URL+"/x.zip", dir, "x.zip", nil); err == nil {
		t.Fatal("sha 不符应失败")
	}
	if data, _ := os.ReadFile(dst); string(data) != "old-good" {
		t.Fatalf("校验失败动了已有正式文件: %q", data)
	}
	if parts, _ := filepath.Glob(filepath.Join(dir, "*.part-*")); len(parts) > 0 {
		t.Fatalf("残留 .part: %v", parts)
	}
}

func TestRepoPathBinding(t *testing.T) {
	for _, u := range []string{
		"https://github.com/evil/liteshell/releases/download/v1/x.zip",
		"https://github.com/Abcd789JK/other/releases/download/v1/x.zip",
		"https://api.github.com/repos/evil/liteshell/releases/latest",
	} {
		if err := validateDownloadURL(u); err == nil && strings.Contains(u, "github.com/") && !strings.Contains(u, "api.") {
			t.Errorf("应拒绝别家仓库: %s", u)
		}
		if err := validateCheckURL(u); err == nil {
			t.Errorf("check 应拒绝别家仓库: %s", u)
		}
	}
	if err := validateDownloadURL("https://github.com/Abcd789JK/liteshell/releases/download/v1/x.zip"); err != nil {
		t.Errorf("本仓库应放行: %v", err)
	}
}
