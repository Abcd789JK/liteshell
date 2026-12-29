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
	"strings"
	"testing"
)

func TestParseVersionBoundaries(t *testing.T) {
	valid := map[string][3]int{
		"1.2.3":       {1, 2, 3},
		"v0.0.0":      {0, 0, 0},
		" v10.20.30 ": {10, 20, 30},
		"01.02.03":    {1, 2, 3},
	}
	for in, want := range valid {
		if got, ok := ParseVersion(in); !ok || got != want {
			t.Errorf("ParseVersion(%q)=%v,%v want %v,true", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"", "v", "1.2", "1.2.3.4", "1..3", ".2.3", "1.2.",
		"-1.2.3", "1.2.-0", "+1.2.3", "1.2.+3",
		"1.2.3-beta", "V1.2.3", "vv1.2.3", "1. 2.3",
		"99999999999999999999.0.0",
	} {
		if _, ok := ParseVersion(in); ok {
			t.Errorf("ParseVersion(%q) 应解析失败", in)
		}
	}
	if !Newer("0.999.999", "v1.0.0") || Newer("1.0.0", "v1.0.0") ||
		Newer("bad", "also-bad") || Newer("1.0.0", "") {
		t.Error("Newer 边界")
	}
}

func TestPickAndSHAAssetBoundaries(t *testing.T) {
	assets := []Asset{
		{Name: "liteshell-0.4.0-windows-amd64.zip", URL: "first"},
		{Name: "liteshell-0.4.0-windows-amd64.zip", URL: "second"},
		{Name: "LITESHELL-0.4.0-windows-amd64-setup.exe"},
		{Name: "liteshell-0.4.0-windows-amd64.zip.sha256.bak"},
	}
	got := PickAssets("windows", "0.4.0", assets) // tag 无 v 也认
	if len(got) != 1 || got[0].URL != "first" {
		t.Fatalf("PickAssets 重复/大小写 = %+v", got)
	}
	if PickAssets("plan9", "v0.4.0", assets) != nil ||
		PickAssets("", "v0.4.0", assets) != nil ||
		len(PickAssets("linux", "v0.4.0", nil)) != 0 {
		t.Error("PickAssets 未知平台/空资产")
	}
	if _, ok := SHAAsset(assets, "liteshell-0.4.0-windows-amd64.zip"); ok {
		t.Error("SHAAsset 不应认 .sha256.bak")
	}
	if _, ok := SHAAsset(nil, "x.zip"); ok {
		t.Error("SHAAsset 空资产")
	}
	want := []string{
		"liteshell-9.9.9-windows-amd64.zip",
		"liteshell-9.9.9-windows-amd64-setup.exe",
		"liteshell-9.9.9-linux-amd64.tar.gz",
		"liteshell-9.9.9-macos-universal.dmg",
	}
	if strings.Join(assetNames("9.9.9"), ",") != strings.Join(want, ",") {
		t.Errorf("assetNames 顺序 = %v", assetNames("9.9.9"))
	}
}

func TestVerifySHA256Boundaries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pkg.zip")
	data := []byte("pkg")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	for _, okText := range []string{
		hexSum,
		strings.ToUpper(hexSum) + "  pkg.zip",
		hexSum + " *pkg.zip", // 二进制标记
		"  " + hexSum + "  pkg.zip\n",
	} {
		if err := VerifySHA256(path, okText); err != nil {
			t.Errorf("VerifySHA256(%q) 应通过: %v", okText, err)
		}
	}
	for _, badText := range []string{
		"", " \n", hexSum + "  other.zip", hexSum + "  ./pkg.zip",
		"zzzz  pkg.zip", hexSum[:63] + "  pkg.zip",
	} {
		if err := VerifySHA256(path, badText); err == nil {
			t.Errorf("VerifySHA256(%q) 应失败", badText)
		}
	}
	if err := VerifySHA256(filepath.Join(dir, "missing.zip"), hexSum); err == nil {
		t.Error("文件不存在应失败")
	}
}

func TestValidateURLsBoundaries(t *testing.T) {
	for _, u := range []string{
		"https://github.com/Abcd789JK/liteshell/releases/download/v1/b.zip",
		"https://objects.githubusercontent.com/x",
		"https://release-assets.githubusercontent.com/x",
	} {
		if err := validateDownloadURL(u); err != nil {
			t.Errorf("validateDownloadURL(%q) 应通过: %v", u, err)
		}
	}
	for _, u := range []string{
		"http://github.com/x",
		"https://github.com@evil.example.com/x", // userinfo 混淆
		"https://user:pass@github.com/x",        // 白名单 host 带 userinfo
		"https://user@objects.githubusercontent.com/x",
		"https://sub.github.com/x",
		"https://githubusercontent.com/x",
		"ftp://github.com/x",
		"://bad",
		"",
	} {
		if err := validateDownloadURL(u); err == nil {
			t.Errorf("validateDownloadURL(%q) 应拒绝", u)
		}
	}
	for _, u := range []string{
		"https://api.github.com/repos/Abcd789JK/liteshell/releases/latest",
		"https://github.com/Abcd789JK/liteshell/releases/latest",
		"http://127.0.0.1:1234/api",
		"http://localhost:1234/api",
	} {
		if err := validateCheckURL(u); err != nil {
			t.Errorf("validateCheckURL(%q) 应通过: %v", u, err)
		}
	}
	for _, u := range []string{
		"http://github.com/x",
		"https://evil.example.com/x",
		"http://127.0.0.1@evil.example.com/x",
		"https://user:pass@github.com/x",
		"https://user@api.github.com/x",
		"http://user:pass@127.0.0.1:1234/api",
		"http://192.168.1.1/x",
		"",
	} {
		if err := validateCheckURL(u); err == nil {
			t.Errorf("validateCheckURL(%q) 应拒绝", u)
		}
	}
}

func TestFetchLatestAPISuccessAndErrors(t *testing.T) {
	var webHit bool
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"v0.5.0","name":"r","assets":[{"name":"a.zip","browser_download_url":"https://github.com/a.zip","size":3}]}`))
	})
	mux.HandleFunc("/empty-tag", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"","assets":[]}`))
	})
	mux.HandleFunc("/bad-json", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{oops`))
	})
	mux.HandleFunc("/err500", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	})
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		webHit = true
		http.Redirect(w, r, "/releases/tag/v9.9.9", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	web := srv.URL + "/releases/latest"

	rel, err := FetchLatestWithFallback(context.Background(), srv.URL+"/ok", web)
	if err != nil || rel.Tag != "v0.5.0" || len(rel.Assets) != 1 || rel.Assets[0].Size != 3 {
		t.Fatalf("API 成功路径 rel=%+v err=%v", rel, err)
	}
	// 200 但 tag 空/非法：不能当「已是最新」放行。
	if _, err := FetchLatestWithFallback(context.Background(), srv.URL+"/empty-tag", web); err == nil {
		t.Error("空 tag 应报错")
	}
	// 非限额错误不降级网页。
	for _, p := range []string{"/bad-json", "/err500"} {
		webHit = false
		_, err := FetchLatestWithFallback(context.Background(), srv.URL+p, web)
		if err == nil || errors.Is(err, ErrRateLimited) || webHit {
			t.Errorf("%s err=%v webHit=%v，应直接报错不降级", p, err, webHit)
		}
	}
}

func TestFetchLatestWebBoundaries(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"200带Location", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/releases/tag/v9.9.9")
			w.WriteHeader(200)
		}},
		{"重定向到非法tag", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/releases/tag/nightly", http.StatusFound)
		}},
		{"重定向无tag", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/releases", http.StatusFound)
		}},
		{"外站Location", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://evil.example.com/a/b/releases/tag/v9.9.9")
			w.WriteHeader(http.StatusFound)
		}},
	}
	for _, c := range cases {
		mux := http.NewServeMux()
		mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) })
		mux.HandleFunc("/releases/latest", c.handler)
		srv := httptest.NewServer(mux)
		_, err := FetchLatestWithFallback(context.Background(), srv.URL+"/api", srv.URL+"/releases/latest")
		srv.Close()
		if err == nil || !errors.Is(err, ErrRateLimited) {
			t.Errorf("%s err=%v，应降级失败且保留限额标记", c.name, err)
		}
	}
	for in, want := range map[string]string{
		"https://github.com/a/b/releases/tag/v1.2.3?x=1": "v1.2.3",
		"/a/b/releases/tag/v1.2.3/":                      "v1.2.3",
		"/a/b/releases/tag/":                             "",
		"/a/b/releases/tag":                              "",
		"http://[::1":                                    "",
	} {
		if got := tagFromLocation(in); got != want {
			t.Errorf("tagFromLocation(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDownloadNameAndErrorPaths(t *testing.T) {
	for _, name := range []string{"", ".", "..", "a/b.zip", `a\b.zip`, "../x.zip", "x\x00.zip"} {
		_, err := Download(context.Background(), "https://github.com/x.zip", t.TempDir(), name, nil)
		if err == nil || !strings.Contains(err.Error(), "文件名不合法") {
			t.Errorf("Download name=%q err=%v，应在文件名校验拒绝", name, err)
		}
	}
	// 非 200：不留目标文件和 .part。
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	dir := t.TempDir()
	if _, err := Download(context.Background(), srv.URL+"/x.zip", dir, "x.zip", nil); err == nil {
		t.Fatal("404 应报错")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("404 后目录残留 %v", entries)
	}
	if _, err := FetchText(context.Background(), srv.URL+"/x.sha256"); err == nil {
		t.Error("FetchText 404 应报错")
	}
}

func TestDownloadChunkedOversizeAndProgress(t *testing.T) {
	old := maxDownloadBytes
	maxDownloadBytes = 8
	defer func() { maxDownloadBytes = old }()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			sum := sha256.Sum256([]byte("0123456789"))
			w.Write([]byte(hex.EncodeToString(sum[:]) + "  x.zip\n"))
			return
		}
		fl := w.(http.Flusher)
		w.Write([]byte("01234567"))
		fl.Flush() // chunked，无 ContentLength，走流式上限
		w.Write([]byte("89"))
		fl.Flush()
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	dir := t.TempDir()
	if _, err := Download(context.Background(), srv.URL+"/x.zip", dir, "x.zip", nil); err == nil {
		t.Fatal("chunked 超限应报错")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("超限后目录残留 %v", entries)
	}

	maxDownloadBytes = old
	var lastDone, lastTotal int64
	path, err := Download(context.Background(), srv.URL+"/x.zip", dir, "x.zip",
		func(done, total int64) { lastDone, lastTotal = done, total })
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "0123456789" {
		t.Fatalf("内容 %q", data)
	}
	if lastDone != 10 || lastTotal != -1 {
		t.Errorf("progress done=%d total=%d，chunked total 应为 -1", lastDone, lastTotal)
	}
}

func TestDownloadRedirectPolicy(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/downgrade", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://github.com/x.zip", http.StatusFound)
	})
	mux.HandleFunc("/evil", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/x.zip", http.StatusFound)
	})
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/real", http.StatusFound)
	})
	mux.HandleFunc("/real", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("real-data"))
	})
	mux.HandleFunc("/ok.sha256", func(w http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256([]byte("real-data"))
		w.Write([]byte(hex.EncodeToString(sum[:]) + "  x.zip\n"))
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	allowTestServer(t, srv)
	for _, p := range []string{"/downgrade", "/evil"} {
		if _, err := Download(context.Background(), srv.URL+p, t.TempDir(), "x.zip", nil); err == nil {
			t.Errorf("重定向 %s 应拒绝", p)
		}
	}
	path, err := Download(context.Background(), srv.URL+"/ok", t.TempDir(), "x.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "real-data" {
		t.Fatalf("同 host 重定向内容 %q", data)
	}
}

func TestVerifyAssetFetchFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pkg.zip")
	if err := os.WriteFile(path, []byte("pkg"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte("0000  pkg.zip"))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	assets := []Asset{{Name: "pkg.zip.sha256", URL: srv.URL + "/pkg.zip.sha256"}}
	if err := VerifyAsset(context.Background(), assets, "pkg.zip", path); err == nil {
		t.Error("校验文件 404 应报错")
	}
	assets[0].URL = srv.URL + "/wrong"
	if err := VerifyAsset(context.Background(), assets, "pkg.zip", path); err == nil {
		t.Error("哈希不一致应报错")
	}
	assets[0].URL = "https://evil.example.com/pkg.zip.sha256"
	if err := VerifyAsset(context.Background(), assets, "pkg.zip", path); err == nil {
		t.Error("校验文件 host 不在白名单应报错")
	}
}

func TestSetVersionEmptyKeepsUA(t *testing.T) {
	old := userAgent()
	defer func() { userAgentValue.Store(old) }()
	SetVersion("1.2.3")
	if userAgent() != "LiteShell/1.2.3" {
		t.Fatalf("userAgent=%q", userAgent())
	}
	SetVersion("")
	if userAgent() != "LiteShell/1.2.3" {
		t.Fatalf("空版本不应覆盖 userAgent=%q", userAgent())
	}
}

func TestValidateURLsHostCaseAndPort(t *testing.T) {
	for _, u := range []string{
		"https://GitHub.com/Abcd789JK/liteshell/a/b.zip",
		"https://github.com:443/Abcd789JK/liteshell/a/b.zip",
		"https://OBJECTS.GITHUBUSERCONTENT.COM:443/x",
		"https://github.com./Abcd789JK/liteshell/a/b.zip",
	} {
		if err := validateDownloadURL(u); err != nil {
			t.Errorf("validateDownloadURL(%q) 应通过: %v", u, err)
		}
	}
	for _, u := range []string{
		"https://github.com:8443/x",
		"https://github.com:80/x",
		"https://user:pass@GitHub.com:443/x",
		"https://evil.example.com:443/x",
		"http://GitHub.com:443/x",
	} {
		if err := validateDownloadURL(u); err == nil {
			t.Errorf("validateDownloadURL(%q) 应拒绝", u)
		}
	}
	for _, u := range []string{
		"https://API.GitHub.com/repos/Abcd789JK/liteshell/releases/latest",
		"https://github.com:443/Abcd789JK/liteshell/releases/latest",
		"https://github.com./Abcd789JK/liteshell/releases/latest",
		"http://127.0.0.1:1234/api",
		"http://localhost:1234/api",
	} {
		if err := validateCheckURL(u); err != nil {
			t.Errorf("validateCheckURL(%q) 应通过: %v", u, err)
		}
	}
	for _, u := range []string{
		"https://github.com:8443/x",
		"https://api.github.com:80/x",
		"https://user:pass@GitHub.com:443/x",
		"https://evil.example.com:443/x",
		"http://GitHub.com:443/x",
	} {
		if err := validateCheckURL(u); err == nil {
			t.Errorf("validateCheckURL(%q) 应拒绝", u)
		}
	}
}

func TestFetchTextSizeLimit(t *testing.T) {
	exact := strings.Repeat("a", 64<<10)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/over" {
			w.Write([]byte(exact + "b"))
			return
		}
		w.Write([]byte(exact))
	}))
	defer srv.Close()
	allowTestServer(t, srv)
	got, err := FetchText(context.Background(), srv.URL+"/exact")
	if err != nil || got != exact {
		t.Errorf("恰好 64KB 应正常返回: len=%d err=%v", len(got), err)
	}
	got, err = FetchText(context.Background(), srv.URL+"/over")
	if err == nil || got != "" {
		t.Errorf("超过 64KB 应明确报错且不返回截断文本: len=%d err=%v", len(got), err)
	}
}
