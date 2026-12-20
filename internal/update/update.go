// 在线升级：查 GitHub Releases、选资产、下载校验。只下载不自动替换。
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const LatestURL = "https://api.github.com/repos/Abcd789JK/liteshell/releases/latest"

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
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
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

// PickAssets 按平台挑可下载包（不含 .sha256），Windows 给便携+安装包两个。
func PickAssets(goos string, assets []Asset) []Asset {
	var suffixes []string
	switch goos {
	case "windows":
		suffixes = []string{"-windows-amd64.zip", "-windows-amd64-setup.exe"}
	case "darwin":
		suffixes = []string{"-macos-universal.dmg"}
	case "linux":
		suffixes = []string{"-linux-amd64.tar.gz"}
	default:
		return nil
	}
	var out []Asset
	for _, suf := range suffixes {
		for _, a := range assets {
			if strings.HasSuffix(a.Name, suf) {
				out = append(out, a)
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
	fields := strings.Fields(shaText)
	if len(fields) == 0 {
		return fmt.Errorf("校验文件是空的")
	}
	want := strings.ToLower(fields[0])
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

func client() *http.Client { return &http.Client{Timeout: 30 * time.Second} }

// FetchLatest 拉最新 Release；url 可注入便于测试替身，空用官方地址。
func FetchLatest(ctx context.Context, url string) (*Release, error) {
	if url == "" {
		url = LatestURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "LiteShell")
	resp, err := client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub 返回 %s", resp.Status)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

// Download 下载到 dir/name，先写 .part，成功改名；progress 回调已下/总字节。
func Download(ctx context.Context, url, dir, name string, progress func(done, total int64)) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "LiteShell")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载返回 %s", resp.Status)
	}
	part := filepath.Join(dir, name+".part")
	f, err := os.Create(part)
	if err != nil {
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
	if err := f.Close(); err != nil {
		os.Remove(part)
		return "", err
	}
	dst := filepath.Join(dir, name)
	if err := os.Rename(part, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// FetchText 拉小文本（.sha256 校验文件）。
func FetchText(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "LiteShell")
	resp, err := client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub 返回 %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return string(b), err
}
