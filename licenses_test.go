package main

// 许可登记与内嵌检查：随包依赖必须登记在 THIRD_PARTY_LICENSES.md，
// LICENSE 与它嵌进程序在设置「关于」查看，三平台包不带松散许可文件。

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// shippedModules 实际随包的模块（三平台 go list -deps 并集，
// 不含仅构建工具/模块图里的 rpm、compress、xz、go-crypto、circl）。
var shippedModules = []string{
	"github.com/egoist/mygo",
	"github.com/pkg/sftp",
	"github.com/zalando/go-keyring",
	"golang.org/x/crypto",
	"golang.org/x/net",
	"github.com/ebitengine/purego",
	"github.com/go-text/typesetting",
	"github.com/godbus/dbus/v5",
	"github.com/kr/fs",
	"github.com/danieljoos/wincred",
	"golang.org/x/image",
	"golang.org/x/sys",
	"golang.org/x/text",
	"libghostty-vt",
	"iTerm2-Color-Schemes",
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestThirdPartyLicensesRegistered(t *testing.T) {
	doc := readRepoFile(t, "THIRD_PARTY_LICENSES.md")
	for _, m := range shippedModules {
		if !strings.Contains(doc, m) {
			t.Errorf("THIRD_PARTY_LICENSES.md 没登记随包依赖 %s", m)
		}
	}
}

func TestLicensesEmbeddedNotLoose(t *testing.T) {
	var cfg struct {
		Resources []string `json:"resources"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "mygo.json")), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, r := range cfg.Resources {
		if r == "LICENSE" || r == "THIRD_PARTY_LICENSES.md" {
			t.Errorf("mygo.json resources 不应再带松散许可文件 %s", r)
		}
	}
	mainGo := readRepoFile(t, "main.go")
	for _, want := range []string{"//go:embed LICENSE", "//go:embed THIRD_PARTY_LICENSES.md", "app.Run(iconPNG,"} {
		if !strings.Contains(mainGo, want) {
			t.Errorf("main.go 没内嵌许可：缺 %q", want)
		}
	}
	settings := readRepoFile(t, "internal/app/settings.go")
	for _, want := range []string{"开源许可", "查看许可"} {
		if !strings.Contains(settings, want) {
			t.Errorf("设置关于页缺 %q", want)
		}
	}
	rel := readRepoFile(t, ".github/workflows/release.yml")
	if !strings.Contains(rel, "LiteShell.exe ghostty-vt.dll)") {
		t.Error("release.yml Windows zip 应只带 LiteShell.exe 与 ghostty-vt.dll")
	}
	if strings.Contains(rel, "LICENSE") {
		t.Error("release.yml 不应再检查或打包松散许可文件")
	}
	nsi := readRepoFile(t, "packaging/windows/liteshell.nsi")
	for _, gone := range []string{`File "${SRCDIR}\LICENSE"`, `File "${SRCDIR}\THIRD_PARTY_LICENSES.md"`} {
		if strings.Contains(nsi, gone) {
			t.Errorf("liteshell.nsi 不应再安装松散许可文件：%s", gone)
		}
	}
	for _, want := range []string{`Delete "$INSTDIR\LICENSE"`, `Delete "$INSTDIR\THIRD_PARTY_LICENSES.md"`} {
		if strings.Count(nsi, want) < 2 {
			t.Errorf("liteshell.nsi 应在升级与卸载时清理旧松散许可文件：%s", want)
		}
	}
	readme := readRepoFile(t, "README.md")
	if !strings.Contains(readme, "设置「关于」") || strings.Contains(readme, "每个发布包里都带") {
		t.Error("README 应说明许可在设置关于页查看、发布包不带松散文件")
	}
	doc := readRepoFile(t, "THIRD_PARTY_LICENSES.md")
	if !strings.Contains(doc, "设置「关于」") || strings.Contains(doc, "进每个发布包") {
		t.Error("THIRD_PARTY_LICENSES.md 应说明许可内嵌在设置关于页")
	}
}
