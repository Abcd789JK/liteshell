// 在线升级：查 GitHub Releases、选资产、下载校验。只下载不自动替换。
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const LatestURL = "https://api.github.com/repos/Abcd789JK/liteshell/releases/latest"
const LatestWebURL = "https://github.com/Abcd789JK/liteshell/releases/latest"

// ErrRateLimited GitHub API 未认证限额（403/429），与网络不通区分。
var ErrRateLimited = errors.New("接口限额")

// userAgentValue 原子存取：SetVersion 与并发请求读 UA 不竞态。
var userAgentValue atomic.Value // string

func userAgent() string {
	if v, ok := userAgentValue.Load().(string); ok && v != "" {
		return v
	}
	return "LiteShell"
}

// SetVersion 设置请求 User-Agent 里的版本号。
func SetVersion(v string) {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v, " \t\r\n") || len(v) > 64 {
		return // 非法版本不进请求头
	}
	userAgentValue.Store("LiteShell/" + v)
}

type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

type Release struct {
	Tag    string  `json:"tag_name"`
	Name   string  `json:"name"`
	Body   string  `json:"body"`
	Assets []Asset `json:"assets"`
}

// ParseVersion 解析 v1.2.3 / 1.2.3，返回三段数字。
func ParseVersion(v string) ([3]int, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		// 只认纯数字段：Atoi 会放行 +1、-0 这类非版本写法。
		if p == "" {
			return [3]int{}, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return [3]int{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// Newer latest 是否比 current 新；任一解析不了返回 false。
func Newer(current, latest string) bool {
	c, ok1 := ParseVersion(current)
	l, ok2 := ParseVersion(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// assetSuffixes 各平台资产后缀，唯一定义：PickAssets 与降级拼名共用，
// 与 release.yml 顶层 env ASSET_NAMES 对照（assets_workflow_test.go 校验）。
var assetSuffixes = map[string][]string{
	"windows": {"-windows-amd64.zip", "-windows-amd64-setup.exe"},
	"darwin":  {"-macos-universal.dmg"},
	"linux":   {"-linux-amd64.tar.gz"},
}

// assetNames 某版本全部资产名（不含 .sha256），顺序固定。
func assetNames(ver string) []string {
	var out []string
	for _, goos := range []string{"windows", "linux", "darwin"} {
		for _, suf := range assetSuffixes[goos] {
			out = append(out, "liteshell-"+ver+suf)
		}
	}
	return out
}

// PickAssets 按平台与目标版本精确挑包：名字必须是
// liteshell-<版本>-<平台后缀>，同 Release 混入旧包/同后缀杂文件不挑，
// 每种包只出一个。
func PickAssets(goos, tag string, assets []Asset) []Asset {
	ver := strings.TrimPrefix(tag, "v")
	suffixes, ok := assetSuffixes[goos]
	if !ok {
		return nil
	}
	var out []Asset
	for _, suf := range suffixes {
		want := "liteshell-" + ver + suf
		for _, a := range assets {
			if a.Name == want {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// SHAAsset 找某资产对应的 .sha256 校验资产。
func SHAAsset(assets []Asset, name string) (Asset, bool) {
	for _, a := range assets {
		if a.Name == name+".sha256" {
			return a, true
		}
	}
	return Asset{}, false
}

// VerifySHA256 文件哈希与校验文本（首字段为 hex）比对。
func VerifySHA256(path, shaText string) error {
	return verifySHA256Named(path, filepath.Base(path), shaText)
}

// verifySHA256Named 同 VerifySHA256，期望文件名自定
// （.part 临时文件校验时按正式名核对校验文件里的文件名）。
func verifySHA256Named(path, expectName, shaText string) error {
	fields := strings.Fields(shaText)
	if len(fields) == 0 {
		return fmt.Errorf("校验文件是空的")
	}
	want := strings.ToLower(fields[0])
	if len(want) != 64 {
		return fmt.Errorf("校验文件里的 SHA-256 不合法")
	}
	if _, err := hex.DecodeString(want); err != nil {
		return fmt.Errorf("校验文件里的 SHA-256 不合法")
	}
	if len(fields) > 1 {
		// 校验文件里写了文件名就必须对上，防拿错包的校验蒙混。
		if name := strings.TrimPrefix(fields[1], "*"); name != expectName {
			return fmt.Errorf("校验文件对应的是 %s，不是 %s", name, expectName)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		return fmt.Errorf("SHA-256 不一致（期望 %s，实际 %s）", want, got)
	}
	return nil
}

// VerifyAsset 校验下载包：缺 .sha256 资产直接报错，不当校验通过。
func VerifyAsset(ctx context.Context, assets []Asset, name, path string) error {
	sha, ok := SHAAsset(assets, name)
	if !ok {
		return fmt.Errorf("校验文件 %s.sha256 缺失", name)
	}
	text, err := FetchText(ctx, sha.URL)
	if err != nil {
		return fmt.Errorf("校验文件拉不到：%w", err)
	}
	if err := VerifySHA256(path, text); err != nil {
		return fmt.Errorf("校验没通过：%w", err)
	}
	return nil
}

// downloadAllowedHosts 资产/校验文件允许的 host（GitHub 官方域名）。
var downloadAllowedHosts = []string{
	"github.com", "api.github.com",
	"objects.githubusercontent.com", "release-assets.githubusercontent.com",
}

// httpClient 测试可注入（自签证书的测试服务器）。
var httpClient *http.Client

// downloadTimeout 包体下载专用：9MB 包在慢网下 30 秒不够。
// 仍有总上限防挂死，ctx 取消可随时打断。
const downloadTimeout = 10 * time.Minute

func client() *http.Client { return clientTimeout(30 * time.Second) }

func clientTimeout(timeout time.Duration) *http.Client {
	c := &http.Client{Timeout: timeout}
	if httpClient != nil {
		cc := *httpClient
		c = &cc
		if c.Timeout == 0 {
			c.Timeout = timeout
		}
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("重定向太多")
		}
		return validateDownloadURL(req.URL.String()) // https→http 降级/跳白名单外都拒
	}
	return c
}

// hostMatches 域名大小写不敏感、尾随点与无点等价（同一 DNS 名，
// TLS 证书仍按该域名校验）；allowed 带端口时须精确匹配该端口，
// 不带端口时只放行无端口或显式默认端口 443。
func hostMatches(u *url.URL, allowed string) bool {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if i := strings.LastIndex(allowed, ":"); i >= 0 {
		return host == strings.TrimSuffix(strings.ToLower(allowed[:i]), ".") &&
			u.Port() == allowed[i+1:]
	}
	if host != strings.TrimSuffix(strings.ToLower(allowed), ".") {
		return false
	}
	return u.Port() == "" || u.Port() == "443"
}

// sameHost 两地址 host 是否等价（大小写/尾随点不敏感，
// https 显式 443 与无端口等价，其余端口须一致）。
func sameHost(a, b *url.URL) bool {
	ha := strings.TrimSuffix(strings.ToLower(a.Hostname()), ".")
	hb := strings.TrimSuffix(strings.ToLower(b.Hostname()), ".")
	if ha != hb {
		return false
	}
	pa, pb := a.Port(), b.Port()
	if a.Scheme == "https" && pa == "443" {
		pa = ""
	}
	if b.Scheme == "https" && pb == "443" {
		pb = ""
	}
	return pa == pb
}

// repoPathOK 路径是否绑定本仓库：github.com 须
// /Abcd789JK/liteshell/...，api.github.com 须
// /repos/Abcd789JK/liteshell/...（大小写不敏感，编码段不认）。
// objects/release-assets 是重定向目标、路径不透明，靠来源
// github.com 链接的仓库绑定把关，这里不查路径。
func repoPathOK(u *url.URL) bool {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	switch host {
	case "github.com":
		return len(parts) >= 2 && strings.EqualFold(parts[0], "Abcd789JK") &&
			strings.EqualFold(parts[1], "liteshell")
	case "api.github.com":
		return len(parts) >= 3 && parts[0] == "repos" &&
			strings.EqualFold(parts[1], "Abcd789JK") &&
			strings.EqualFold(parts[2], "liteshell")
	}
	return true // 非 GitHub 主域（测试注入 host/资产 CDN）不查路径
}

// validateDownloadURL 资产 URL 必须 https、host 在白名单，
// 且 GitHub 主域路径绑定本仓库（防借白名单下别家仓库的包）。
func validateDownloadURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return fmt.Errorf("下载地址不是 https，拒绝：%s", raw)
	}
	if u.User != nil {
		return fmt.Errorf("下载地址带 userinfo，拒绝：%s", raw)
	}
	for _, h := range downloadAllowedHosts {
		if hostMatches(u, h) {
			if !repoPathOK(u) {
				return fmt.Errorf("下载地址不属于本仓库，拒绝：%s", raw)
			}
			return nil
		}
	}
	return fmt.Errorf("下载地址 host 不在 GitHub 白名单，拒绝：%s", u.Host)
}

// validateCheckURL 检查更新的 API/网页地址：官方 https，或调用方注入的
// 本机测试地址（loopback，服务器数据进不了这里）。
func validateCheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.User != nil {
		return fmt.Errorf("检查更新地址不合法，拒绝：%s", raw)
	}
	if u.Scheme == "https" && (hostMatches(u, "api.github.com") || hostMatches(u, "github.com")) {
		if repoPathOK(u) {
			return nil
		}
		return fmt.Errorf("检查更新地址不属于本仓库，拒绝：%s", raw)
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || strings.EqualFold(u.Hostname(), "localhost")) {
		return nil
	}
	return fmt.Errorf("检查更新地址不合法，拒绝：%s", raw)
}

// FetchLatest 拉最新 Release；url 可注入便于测试替身，空用官方地址。
// API 限额（403/429）时降级走网页重定向解析 tag，不占 API 限额。
func FetchLatest(ctx context.Context, url string) (*Release, error) {
	return FetchLatestWithFallback(ctx, url, LatestWebURL)
}

// FetchLatestWithFallback 同 FetchLatest，webURL 可注入便于测试替身。
func FetchLatestWithFallback(ctx context.Context, apiURL, webURL string) (*Release, error) {
	if apiURL == "" {
		apiURL = LatestURL
	}
	rel, err := fetchLatestAPI(ctx, apiURL)
	if err == nil {
		return rel, nil
	}
	if !errors.Is(err, ErrRateLimited) {
		return nil, err
	}
	rel, ferr := fetchLatestWeb(ctx, webURL)
	if ferr != nil {
		return nil, fmt.Errorf("%w，降级检查也失败：%v", ErrRateLimited, ferr)
	}
	return rel, nil
}

func fetchLatestAPI(ctx context.Context, url string) (*Release, error) {
	if err := validateCheckURL(url); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent())
	resp, err := client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("%w（服务器返回 %s）", ErrRateLimited, resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("服务器返回 %s", resp.Status)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	if _, ok := ParseVersion(rel.Tag); !ok {
		// 空/非法 tag 不能当「已是最新」放行。
		return nil, fmt.Errorf("服务器返回的版本号不合法：%q", rel.Tag)
	}
	return &rel, nil
}

// fetchLatestWeb 不跟随重定向，从 Location 解析最新 tag，资产按命名规律拼下载链接。
func fetchLatestWeb(ctx context.Context, webURL string) (*Release, error) {
	if err := validateCheckURL(webURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, webURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent())
	c := client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	loc := resp.Header.Get("Location")
	tag := tagFromLocation(loc)
	// Location 绝对地址的 host 必须与请求一致，外站 tag 不采信；
	// 相对地址无 host，视为同站。比较口径与 validateCheckURL 一致：
	// 大小写/尾随点等价，显式默认端口与无端口等价。
	if lu, err := url.Parse(loc); err != nil || (lu.Host != "" && !sameHost(lu, req.URL)) {
		tag = ""
	}
	// 只认重定向响应里的合法版本 tag，其余当降级失败。
	if resp.StatusCode < 300 || resp.StatusCode >= 400 || tag == "" {
		return nil, fmt.Errorf("网页返回 %s，未解析到版本", resp.Status)
	}
	if _, ok := ParseVersion(tag); !ok {
		return nil, fmt.Errorf("网页返回的版本号不合法：%q", tag)
	}
	ver := strings.TrimPrefix(tag, "v")
	base := strings.TrimSuffix(webURL, "/releases/latest")
	names := assetNames(ver)
	rel := &Release{Tag: tag, Name: tag, Body: ""}
	for _, name := range names {
		dl := base + "/releases/download/" + tag + "/" + name
		rel.Assets = append(rel.Assets,
			Asset{Name: name, URL: dl},
			Asset{Name: name + ".sha256", URL: dl + ".sha256"})
	}
	return rel, nil
}

// tagFromLocation 从 .../releases/tag/vX.Y.Z 形式的地址取 tag。
func tagFromLocation(loc string) string {
	u, err := url.Parse(loc)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == "releases" && parts[i+1] == "tag" {
			return parts[i+2]
		}
	}
	return ""
}

// maxDownloadBytes 下载大小上限，防异常响应写满磁盘。
var maxDownloadBytes int64 = 512 << 20

// Download 下载到 dir/name：先写 .part，拉同目录 <url>.sha256
// 校验通过后才 rename 成正式名；校验失败不留正式文件、
// 不动已有的同名旧文件。progress 回调已下/总字节。
func Download(ctx context.Context, url, dir, name string, progress func(done, total int64)) (string, error) {
	if name == "" || name == "." || name == ".." ||
		name != filepath.Base(name) || strings.ContainsAny(name, "/\\\x00") {
		return "", fmt.Errorf("下载文件名不合法：%s", name)
	}
	if err := validateDownloadURL(url); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// 已存在的目录 MkdirAll 不改权限；自有 update 子目录收紧到 0700，
	// 回退的 Downloads 等用户目录不动。
	if filepath.Base(dir) == "update" {
		_ = os.Chmod(dir, 0o700)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := clientTimeout(downloadTimeout).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载返回 %s", resp.Status)
	}
	if resp.ContentLength > maxDownloadBytes {
		return "", fmt.Errorf("下载包过大（%d 字节，上限 %d）", resp.ContentLength, maxDownloadBytes)
	}
	// 随机临时名 + O_EXCL：预置同名链接不跟随截断。
	f, err := os.CreateTemp(dir, name+".part-*")
	if err != nil {
		return "", err
	}
	part := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(part)
		return "", err
	}
	var done int64
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(part)
				return "", werr
			}
			done += int64(n)
			if done > maxDownloadBytes {
				f.Close()
				os.Remove(part)
				return "", fmt.Errorf("下载包过大（超过上限 %d 字节）", maxDownloadBytes)
			}
			if progress != nil {
				progress(done, resp.ContentLength)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(part)
			return "", rerr
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(part)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(part)
		return "", err
	}
	// 校验后才 rename：未校验的包不以正式名出现，
	// 调用方/用户不会误用校验没过的包。
	shaText, err := FetchText(ctx, shaURLFor(url))
	if err != nil {
		os.Remove(part)
		return "", fmt.Errorf("校验文件拉不到：%w", err)
	}
	if err := verifySHA256Named(part, name, shaText); err != nil {
		os.Remove(part)
		return "", fmt.Errorf("校验没通过：%w", err)
	}
	dst := filepath.Join(dir, name)
	_ = os.Remove(dst)
	if err := os.Rename(part, dst); err != nil {
		os.Remove(part)
		return "", err
	}
	return dst, nil
}

// shaURLFor 资产 URL 对应的 .sha256 地址（路径加后缀，去查询串）。
func shaURLFor(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw + ".sha256"
	}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	u.Path += ".sha256"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// FetchText 拉小文本（.sha256 校验文件）。
func FetchText(ctx context.Context, url string) (string, error) {
	if err := validateDownloadURL(url); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("服务器返回 %s", resp.Status)
	}
	// 多读 1 字节探超限：超 64KB 明确报错，不返回截断文本。
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil {
		return "", err
	}
	if len(b) > 64<<10 {
		return "", fmt.Errorf("文本超过 64KB 上限，拒绝")
	}
	return string(b), nil
}
