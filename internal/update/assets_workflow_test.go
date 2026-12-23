package update

// 资产名对照：release.yml 顶层 env ASSET_NAMES 是发布侧唯一清单，
// 这里的 assetNames/PickAssets 必须与它逐件对上，改名只改一处会红。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAssetNamesMatchReleaseWorkflow(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var templates []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ASSET_NAMES:") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "ASSET_NAMES:"))
			raw = strings.Trim(raw, "'\"")
			if err := json.Unmarshal([]byte(raw), &templates); err != nil {
				t.Fatalf("ASSET_NAMES 不是 JSON 数组：%v", err)
			}
		}
	}
	if len(templates) == 0 {
		t.Fatal("release.yml 没找到 env ASSET_NAMES 资产清单")
	}
	var want []string
	for _, tpl := range templates {
		want = append(want, strings.ReplaceAll(tpl, "{v}", "9.9.9"))
	}
	got := assetNames("9.9.9")
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, ",") != strings.Join(got, ",") {
		t.Fatalf("资产清单对不上：release.yml %v，update.go %v", want, got)
	}
	// PickAssets 三平台并集也必须正好是这份清单。
	var assets []Asset
	for _, name := range want {
		assets = append(assets, Asset{Name: name})
	}
	var picked []string
	for _, goos := range []string{"windows", "darwin", "linux"} {
		for _, a := range PickAssets(goos, "v9.9.9", assets) {
			picked = append(picked, a.Name)
		}
	}
	sort.Strings(picked)
	if strings.Join(want, ",") != strings.Join(picked, ",") {
		t.Fatalf("PickAssets 并集 %v 与 release.yml 清单 %v 对不上", picked, want)
	}
}
