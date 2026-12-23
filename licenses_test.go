package main

// 许可登记与随包检查：随包依赖必须登记在 THIRD_PARTY_LICENSES.md，
// LICENSE 与它必须经 mygo.json resources 进三平台包，
// Windows zip/NSIS 还要在 release.yml 与 .nsi 里显式带上。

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

func TestLicensesShipInPackages(t *testing.T) {
	var cfg struct {
		Resources []string `json:"resources"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "mygo.json")), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LICENSE", "THIRD_PARTY_LICENSES.md"} {
		found := false
		for _, r := range cfg.Resources {
			if r == want {
				found = true
			}
		}
		if !found {
			t.Errorf("mygo.json resources 没带 %s，tar.gz/dmg 包内就没有许可", want)
		}
	}
	rel := readRepoFile(t, ".github/workflows/release.yml")
	if !strings.Contains(rel, "LiteShell.exe ghostty-vt.dll LICENSE THIRD_PARTY_LICENSES.md") {
		t.Error("release.yml Windows zip 没带 LICENSE/THIRD_PARTY_LICENSES.md")
	}
	nsi := readRepoFile(t, "packaging/windows/liteshell.nsi")
	for _, want := range []string{`File "${SRCDIR}\LICENSE"`, `File "${SRCDIR}\THIRD_PARTY_LICENSES.md"`,
		`Delete "$INSTDIR\LICENSE"`, `Delete "$INSTDIR\THIRD_PARTY_LICENSES.md"`} {
		if !strings.Contains(nsi, want) {
			t.Errorf("liteshell.nsi 缺 %s", want)
		}
	}
}
