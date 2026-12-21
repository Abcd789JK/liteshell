package app

import (
	"os"
	"strings"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/update"
)

// 真实长更新说明（CHANGELOG 最新节）渲染 available 弹窗不崩。
func TestUpdateAvailableRealBody(t *testing.T) {
	raw, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	i := strings.Index(s, "## [")
	j := strings.Index(s[i+1:], "\n## [")
	body := s[i : i+1+j]
	a := fakeApp(t)
	a.syncSettingSignals()
	a.setPage.Set(6)
	a.upd.rel = &update.Release{Tag: "v9.9.9", Body: body, Assets: []update.Asset{
		{Name: "liteshell-9.9.9-windows-amd64.zip"}, {Name: "liteshell-9.9.9-windows-amd64-setup.exe"},
		{Name: "liteshell-9.9.9-macos-universal.dmg"}, {Name: "liteshell-9.9.9-linux-amd64.tar.gz"},
	}}
	a.upd.status.Set("checking")
	a.upd.open.Set(true)
	shot(t, "update-real-checking", a.settingsWindowView, 700, 660, "检查更新")
	a.upd.status.Set("available")
	shot(t, "update-real-available", a.settingsWindowView, 700, 660, "发现新版 v9.9.9", "稍后再说")
	a.upd.status.Set("latest")
	a.upd.detail.Set("当前 9.9.9 已是最新版（最新发布 v9.9.9）。")
	shot(t, "update-real-latest", a.settingsWindowView, 700, 660, "已是最新版")
}
