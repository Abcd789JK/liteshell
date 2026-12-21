package main

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// 按真实顺序走：快速连接（无页签底栏藏）-> 拨号中 -> 开标签 -> 手动断开，
// 断开后底栏和左上连接管理照常显示，文件页出待命空状态，无断线横幅。
func TestBottomVisibleWithTab(t *testing.T) {
	a := fakeApp(t)
	tt := ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	tt.Frame()
	has := func(s string) bool {
		for _, txt := range tt.Texts() {
			if txt == s {
				return true
			}
		}
		return false
	}
	if has("文件") || has("传输") || has("命令") {
		t.Fatal("无页签时底栏应隐藏")
	}
	a.connecting.Set([]string{"server-1"})
	tt.Frame()
	if has("文件") || has("传输") || has("命令") {
		t.Fatal("拨号中底栏应等标签建好一起出现，不先展开")
	}
	term, err := terminal.New(a.termOptions())
	if err != nil {
		t.Fatal(err)
	}
	tb := &tab{id: "t1", connID: "c1", title: "server-1", host: "192.0.2.10", term: term, exited: ui.NewSignal(false)}
	tb.ensureReconnectSignals()
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set("t1")
	tt.Frame()
	a.connecting.Set(nil)
	tt.Frame()
	tt.Frame()
	if !has("文件") {
		t.Fatalf("已连接时底栏应显示，现有 %v", tt.Texts())
	}
	if !a.disconnectTab(tb) {
		t.Fatal("disconnectTab 应成功")
	}
	tt.Frame()
	tt.Frame()
	if !has("文件") || !has("传输") || !has("命令") {
		t.Errorf("断开后底栏应照常显示，现有 %v", tt.Texts())
	}
	if !has("远程文件待命") {
		t.Errorf("断开后文件页应出待命空状态，现有 %v", tt.Texts())
	}
	if !has("连接管理") {
		t.Errorf("断开后左上连接管理应照常显示，现有 %v", tt.Texts())
	}
	if has("已断开连接") || has("立即重连") {
		t.Errorf("断开后不应有断线横幅，现有 %v", tt.Texts())
	}
	if !has("重新连接") {
		t.Errorf("断开后命令栏应有重新连接按钮，现有 %v", tt.Texts())
	}
}
