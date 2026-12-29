package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// allowTestServer 放行 TLS 测试服务器 host 并注入其 client。
func allowTestServer(t *testing.T, srv *httptest.Server) {
	t.Helper()
	host := strings.TrimPrefix(srv.URL, "https://")
	oldHosts, oldClient := downloadAllowedHosts, httpClient
	downloadAllowedHosts = append(append([]string(nil), oldHosts...), host)
	httpClient = srv.Client()
	t.Cleanup(func() { downloadAllowedHosts, httpClient = oldHosts, oldClient })
}

func TestNewer(t *testing.T) {
	cases := []struct {
		cur, lat string
		want     bool
	}{
		{"0.2.0", "v0.2.1", true},
		{"0.2.0", "v0.2.0", false},
		{"0.2.0", "v0.1.9", false},
		{"0.2.0", "v1.0.0", true},
		{"0.9.9", "v0.10.0", true},
		{"bad", "v1.0.0", false},
		{"0.2.0", "nightly", false},
	}
	for _, c := range cases {
		if got := Newer(c.cur, c.lat); got != c.want {
			t.Errorf("Newer(%q,%q)=%v want %v", c.cur, c.lat, got, c.want)
		}
	}
}

func TestPickAssets(t *testing.T) {
	assets := []Asset{
		{Name: "liteshell-0.3.0-windows-amd64.zip"},
		{Name: "liteshell-0.3.0-windows-amd64.zip.sha256"},
		{Name: "liteshell-0.3.0-windows-amd64-setup.exe"},
		{Name: "liteshell-0.3.0-macos-universal.dmg"},
		{Name: "liteshell-0.3.0-linux-amd64.tar.gz"},
	}
	win := PickAssets("windows", "v0.3.0", assets)
	if len(win) != 2 || win[0].Name != "liteshell-0.3.0-windows-amd64.zip" {
		t.Fatalf("windows pick = %+v", win)
	}
	if got := PickAssets("darwin", "v0.3.0", assets); len(got) != 1 {
		t.Fatalf("darwin pick = %+v", got)
	}
	if got := PickAssets("linux", "v0.3.0", assets); len(got) != 1 {
		t.Fatalf("linux pick = %+v", got)
	}
	if _, ok := SHAAsset(assets, "liteshell-0.3.0-windows-amd64.zip"); !ok {
		t.Fatal("sha asset not found")
	}
}

func TestVerifySHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pkg.zip")
	data := []byte("fake package")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	good := hex.EncodeToString(sum[:]) + "  pkg.zip\n"
	if err := VerifySHA256(path, good); err != nil {
		t.Fatalf("good sha rejected: %v", err)
	}
	if err := VerifySHA256(path, "0000  pkg.zip"); err == nil {
		t.Fatal("bad sha accepted")
	}
}

func TestFetchLatestFallbackOnRateLimit(t *testing.T) {
	for _, code := range []int{403, 429} {
		var apiUA, webUA, apiAccept string
		mux := http.NewServeMux()
		mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
			apiUA, apiAccept = r.UserAgent(), r.Header.Get("Accept")
			w.WriteHeader(code)
		})
		mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
			webUA = r.UserAgent()
			http.Redirect(w, r, "/releases/tag/v0.4.0", http.StatusFound)
		})
		srv := httptest.NewServer(mux)
		SetVersion("0.3.0")
		rel, err := FetchLatestWithFallback(context.Background(), srv.URL+"/api", srv.URL+"/releases/latest")
		srv.Close()
		if err != nil {
			t.Fatalf("code %d: %v", code, err)
		}
		if rel.Tag != "v0.4.0" {
			t.Fatalf("code %d tag=%q", code, rel.Tag)
		}
		if apiUA != "LiteShell/0.3.0" || webUA != "LiteShell/0.3.0" {
			t.Fatalf("UA api=%q web=%q", apiUA, webUA)
		}
		if apiAccept != "application/vnd.github+json" {
			t.Fatalf("Accept=%q", apiAccept)
		}
		win := PickAssets("windows", rel.Tag, rel.Assets)
		if len(win) != 2 || win[0].Name != "liteshell-0.4.0-windows-amd64.zip" {
			t.Fatalf("fallback assets=%+v", rel.Assets)
		}
		wantURL := srv.URL + "/releases/download/v0.4.0/liteshell-0.4.0-windows-amd64.zip"
		if win[0].URL != wantURL {
			t.Fatalf("asset URL=%q want %q", win[0].URL, wantURL)
		}
		if sha, ok := SHAAsset(rel.Assets, win[0].Name); !ok || sha.URL != wantURL+".sha256" {
			t.Fatalf("sha asset=%+v ok=%v", sha, ok)
		}
	}
}

func TestFetchLatestRateLimitFallbackFails(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	_, err := FetchLatestWithFallback(context.Background(), srv.URL+"/api", srv.URL+"/releases/latest")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err=%v, want ErrRateLimited", err)
	}
}

func TestTagFromLocation(t *testing.T) {
	cases := map[string]string{
		"https://github.com/Abcd789JK/liteshell/releases/tag/v0.4.0": "v0.4.0",
		"/Abcd789JK/liteshell/releases/tag/v1.2.3":                   "v1.2.3",
		"https://github.com/Abcd789JK/liteshell/releases":            "",
		"": "",
	}
	for in, want := range cases {
		if got := tagFromLocation(in); got != want {
			t.Errorf("tagFromLocation(%q)=%q want %q", in, got, want)
		}
	}
}

func TestVerifyAssetMissingSHA(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pkg.zip")
	if err := os.WriteFile(path, []byte("fake package"), 0o644); err != nil {
		t.Fatal(err)
	}
	assets := []Asset{{Name: "pkg.zip", URL: "https://example.invalid/pkg.zip"}}
	if err := VerifyAsset(context.Background(), assets, "pkg.zip", path); err == nil {
		t.Fatal("missing .sha256 asset accepted")
	}
}

func TestVerifyAssetOK(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pkg.zip")
	data := []byte("fake package")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(hex.EncodeToString(sum[:]) + "  pkg.zip\n"))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	assets := []Asset{
		{Name: "pkg.zip", URL: srv.URL + "/pkg.zip"},
		{Name: "pkg.zip.sha256", URL: srv.URL + "/pkg.zip.sha256"},
	}
	if err := VerifyAsset(context.Background(), assets, "pkg.zip", path); err != nil {
		t.Fatalf("good asset rejected: %v", err)
	}
}

func TestDownloadSizeLimit(t *testing.T) {
	old := maxDownloadBytes
	maxDownloadBytes = 4
	defer func() { maxDownloadBytes = old }()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0123456789"))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	dir := t.TempDir()
	if _, err := Download(context.Background(), srv.URL+"/pkg.zip", dir, "pkg.zip", nil); err == nil {
		t.Fatal("oversized download accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "pkg.zip")); !os.IsNotExist(err) {
		t.Fatalf("oversized file left behind: %v", err)
	}
	if parts, _ := filepath.Glob(filepath.Join(dir, "pkg.zip.part-*")); len(parts) > 0 {
		t.Fatalf("oversized .part left behind: %v", parts)
	}
}

// 混入旧版本同后缀包时只挑目标版本；穿越名拒绝下载。
func TestPickAssetsBindsVersion(t *testing.T) {
	assets := []Asset{
		{Name: "liteshell-0.3.3-windows-amd64.zip"},
		{Name: "liteshell-0.3.4-windows-amd64.zip"},
		{Name: "evil-windows-amd64.zip"},
	}
	got := PickAssets("windows", "v0.3.4", assets)
	if len(got) != 1 || got[0].Name != "liteshell-0.3.4-windows-amd64.zip" {
		t.Fatalf("pick = %+v", got)
	}
	if _, err := Download(context.Background(), "http://127.0.0.1:1/x", t.TempDir(), "../x.zip", nil); err == nil {
		t.Error("穿越名应拒绝")
	}
}

func TestDownloadSuccessAndDirPerm(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			sum := sha256.Sum256([]byte("hello-update"))
			w.Write([]byte(hex.EncodeToString(sum[:]) + "  liteshell-0.3.5-windows-amd64.zip\n"))
			return
		}
		w.Write([]byte("hello-update"))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	dir := filepath.Join(t.TempDir(), "update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path, err := Download(context.Background(), srv.URL, dir, "liteshell-0.3.5-windows-amd64.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "hello-update" {
		t.Fatalf("下载内容不对：%q err=%v", data, err)
	}
	if parts, _ := filepath.Glob(path + ".part-*"); len(parts) > 0 {
		t.Error("成功后不应残留 .part")
	}
	if fi, err := os.Stat(dir); err == nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("update 目录权限 = %o，期望 700", fi.Mode().Perm())
	}
	if _, err := Download(context.Background(), srv.URL, dir, "../evil.zip", nil); err == nil {
		t.Error("带路径的文件名应拒绝")
	}
}

func TestFetchTextAndParseVersion(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("abc123  file.zip\n"))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	got, err := FetchText(context.Background(), srv.URL)
	if err != nil || got != "abc123  file.zip\n" {
		t.Fatalf("FetchText = %q err=%v", got, err)
	}
	if v, ok := ParseVersion("v1.2.3"); !ok || v != [3]int{1, 2, 3} {
		t.Errorf("ParseVersion v1.2.3 = %v %v", v, ok)
	}
	if _, ok := ParseVersion("not-a-version"); ok {
		t.Error("非法版本应解析失败")
	}
}
