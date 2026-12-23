package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/store"
)

// 连接列表单一主人是 cfg.Connections，connsVer 只管触发重画：
// 改 cfg 后 refreshConns，快速连接列表立刻反映新数据、版本号递增。
func TestConnsSingleOwnerCfg(t *testing.T) {
	a := fakeApp(t)
	a.recent.Set(nil)
	a.recentOff.Set(false)
	before := a.connsVer.Peek()
	a.cfg.Connections = append(a.cfg.Connections, store.Connection{
		ID: "c9", Name: "server-9", Host: "192.0.2.99", Port: 22, User: "root", Auth: "password",
	})
	a.refreshConns()
	if a.connsVer.Peek() == before {
		t.Fatal("refreshConns 应递增 connsVer 触发重画")
	}
	found := false
	for _, c := range a.quickConns() {
		if c.ID == "c9" {
			found = true
		}
	}
	if !found {
		t.Fatal("quickConns 应直接读 cfg.Connections，新连接不在列表里")
	}
	a.cfg.Connections = nil
	a.refreshConns()
	if len(a.quickConns()) != 0 {
		t.Fatal("cfg 清空后快速连接列表应为空")
	}
}

// revealLocal 三平台命令组装：GOOS 做参数，Linux CI 也能测 Windows/macOS 分支。
func TestRevealCmdPerPlatform(t *testing.T) {
	local := filepath.Join("dir", "file.bin")
	win := revealCmd("windows", `C:\Users\a\file.bin`)
	if win.Path == "" || !strings.Contains(strings.Join(win.Args, " "), `explorer`) ||
		!strings.Contains(strings.Join(win.Args, " "), `/select,C:\Users\a\file.bin`) {
		t.Errorf("windows reveal 命令不对：%v", win.Args)
	}
	mac := revealCmd("darwin", "/Users/a/file.bin")
	if got := strings.Join(mac.Args, " "); !strings.Contains(got, "open") || !strings.Contains(got, "-R /Users/a/file.bin") {
		t.Errorf("darwin reveal 命令不对：%v", mac.Args)
	}
	lin := revealCmd("linux", local)
	if got := strings.Join(lin.Args, " "); !strings.Contains(got, "xdg-open") || strings.Contains(got, "file.bin") {
		t.Errorf("linux reveal 应打开所在目录：%v", lin.Args)
	}
}
