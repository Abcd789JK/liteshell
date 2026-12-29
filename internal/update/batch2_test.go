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

// S10: 非 https / 非白名单 host 拒绝；重定向降级拒绝。
func TestDownloadRejectsBadURL(t *testing.T) {
	for _, u := range []string{
		"http://github.com/x.zip",
		"https://evil.example.com/x.zip",
		"https://github.com.evil.com/x.zip",
	} {
		if _, err := Download(context.Background(), u, t.TempDir(), "x.zip", nil); err == nil {
			t.Errorf("%s 应拒绝", u)
		}
	}
	if _, err := FetchText(context.Background(), "http://github.com/x.sha256"); err == nil {
		t.Error("FetchText http 应拒绝")
	}
}

// S10: .part 预置链接不跟随。
func TestDownloadPartSymlinkNotFollowed(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			sum := sha256.Sum256([]byte("data"))
			w.Write([]byte(hex.EncodeToString(sum[:]) + "  x.zip\n"))
			return
		}
		w.Write([]byte("data"))
	}))
	defer srv.Close()
	// 测试服务器 host 不在白名单：临时放行该 host 验证 .part 行为，
	// 同时用其自签证书的 client。
	host := strings.TrimPrefix(srv.URL, "https://")
	oldHosts, oldClient := downloadAllowedHosts, httpClient
	downloadAllowedHosts = append(append([]string(nil), oldHosts...), host)
	httpClient = srv.Client()
	t.Cleanup(func() { downloadAllowedHosts, httpClient = oldHosts, oldClient })
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	os.WriteFile(victim, []byte("keep"), 0o600)
	os.Symlink(victim, filepath.Join(dir, "x.zip.part"))
	path, err := Download(context.Background(), srv.URL+"/x.zip", dir, "x.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Fatalf("链接目标被截断: %q", got)
	}
	if got, _ := os.ReadFile(path); string(got) != "data" {
		t.Fatalf("下载内容 %q", got)
	}
	if !strings.HasSuffix(path, "x.zip") {
		t.Fatal(path)
	}
}
