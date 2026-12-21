package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaults(t *testing.T) {
	d := Default()
	if d.Theme != ThemeSystem || d.TerminalFontSize != 12 || d.MonitorIntervalSec != 2 ||
		!d.FollowCd || !d.ConfirmCloseWindow || d.ConfirmCloseSession || d.SchemeFollowAppearance || !d.AutoSelectTab || !d.DangerConfirm {
		t.Errorf("defaults = %+v", d)
	}
	if d.Window.Width != 1680 || d.Window.Height != 1020 || d.Window.LeftW != 210 ||
		d.Window.BottomH != 250 || d.Window.TreeW != 180 || d.Window.Maximized {
		t.Errorf("window defaults = %+v", d.Window)
	}
}

func TestLoadMissingAndPartial(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(filepath.Join(dir, "settings.json"))
	if err != nil || !reflect.DeepEqual(s, Default()) {
		t.Fatalf("missing: %+v err=%v", s, err)
	}
	// 只写一部分，其余取默认；false 要能覆盖默认 true
	p := filepath.Join(dir, "settings.json")
	os.WriteFile(p, []byte(`{"theme":"dark","followCd":false,"window":{"width":1000,"height":700,"x":10,"y":20}}`), 0o600)
	s, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Theme != ThemeDark || s.FollowCd || s.TerminalFontSize != 12 ||
		s.Window.Width != 1000 || s.Window.X != 10 || !s.Window.HasPos || s.Window.LeftW != 210 {
		t.Errorf("partial = %+v", s)
	}
}

func TestLoadBrokenKeepsFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(p, []byte("{坏了"), 0o600)
	s, err := Load(p)
	if err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	if !reflect.DeepEqual(s, Default()) {
		t.Errorf("坏文件应回默认: %+v", s)
	}
	data, _ := os.ReadFile(p)
	if string(data) != "{坏了" {
		t.Error("坏文件不能被覆盖")
	}
}

func TestSanitize(t *testing.T) {
	s := Settings{
		Theme: "neon", TerminalFontSize: 99, MonitorIntervalSec: 4,
		Window: WindowState{Width: 100, Height: 99999, LeftW: 10, BottomH: 9999, TreeW: 1},
	}
	s.Sanitize()
	if s.Theme != ThemeSystem || s.TerminalFontSize != 24 || s.MonitorIntervalSec != 3 {
		t.Errorf("sanitize = %+v", s)
	}
	if s.Window.Width != 900 || s.Window.Height != 10000 || s.Window.LeftW != 170 ||
		s.Window.BottomH != 900 || s.Window.TreeW != 110 {
		t.Errorf("window sanitize = %+v", s.Window)
	}
	s.TerminalFontSize = 2
	s.MonitorIntervalSec = 0 // 0 是关闭档，合法
	s.Sanitize()
	if s.TerminalFontSize != 10 || s.MonitorIntervalSec != 0 {
		t.Errorf("sanitize low = %+v", s)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "settings.json")
	want := Default()
	want.Theme = ThemeLight
	want.ConfirmCloseWindow = true
	want.AutoSelectTab = false
	want.MonitorIface = "eth0"
	want.Window = WindowState{X: -100, Y: 50, HasPos: true, Width: 1400, Height: 900,
		Maximized: true, LeftW: 300, BottomH: 320, TreeW: 220}
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("round trip got %+v err=%v", got, err)
	}
}

func TestVisibleEnough(t *testing.T) {
	areas := []Rect{{X: 0, Y: 0, Width: 1920, Height: 1040}, {X: 1920, Y: 0, Width: 1920, Height: 1040}}
	cases := []struct {
		r    Rect
		want bool
	}{
		{Rect{X: 100, Y: 100, Width: 1280, Height: 800}, true},
		{Rect{X: 2000, Y: 100, Width: 1280, Height: 800}, true},   // 第二块屏
		{Rect{X: -1200, Y: 100, Width: 1280, Height: 800}, false}, // 只剩 80px 露头
		{Rect{X: 100, Y: -700, Width: 1280, Height: 800}, false},  // 标题栏在屏幕外
		{Rect{X: 5000, Y: 100, Width: 1280, Height: 800}, false},  // 完全在外
		{Rect{X: 100, Y: 1030, Width: 1280, Height: 800}, false},  // 只剩一条边
	}
	for _, c := range cases {
		if got := VisibleEnough(c.r, areas); got != c.want {
			t.Errorf("VisibleEnough(%+v) = %v, want %v", c.r, got, c.want)
		}
	}
	if VisibleEnough(Rect{X: 0, Y: 0, Width: 800, Height: 600}, nil) {
		t.Error("没有屏幕信息时不该硬恢复位置")
	}
}

func TestRecentConnections(t *testing.T) {
	var s Settings
	s.TouchRecent("a")
	s.TouchRecent("b")
	s.TouchRecent("a") // 重复连接挪到最前，不重复记
	if len(s.RecentConnections) != 2 || s.RecentConnections[0] != "a" ||
		s.RecentConnections[1] != "b" {
		t.Errorf("recent = %v", s.RecentConnections)
	}
	s.TouchRecent("") // 空 ID 不记（环境变量直连）
	if len(s.RecentConnections) != 2 {
		t.Errorf("recent = %v", s.RecentConnections)
	}
	for i := 0; i < RecentLimit+5; i++ {
		s.TouchRecent(string(rune('a'+i)) + "-id")
	}
	if len(s.RecentConnections) != RecentLimit {
		t.Errorf("上限 %d，实际 %d", RecentLimit, len(s.RecentConnections))
	}
	s.RemoveRecent(s.RecentConnections[0])
	if len(s.RecentConnections) != RecentLimit-1 {
		t.Errorf("RemoveRecent 后 %d 条", len(s.RecentConnections))
	}
	// 已删除连接的残留过滤掉
	got := ValidRecent([]string{"a", "gone", "b"}, map[string]bool{"a": true, "b": true})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("ValidRecent = %v", got)
	}
	// Sanitize 去重、去空、截上限
	s = Settings{RecentConnections: []string{"a", "", "a", "b"}}
	s.Sanitize()
	if len(s.RecentConnections) != 2 || s.RecentConnections[1] != "b" {
		t.Errorf("Sanitize recent = %v", s.RecentConnections)
	}
}

func TestRecentClearStaysEmpty(t *testing.T) {
	valid := map[string]bool{"server-1": true, "server-2": true}
	all := []string{"server-1", "server-2"}

	// 从未连接过：列全部已保存连接方便首连
	var s Settings
	if got := QuickIDs(s.RecentConnections, s.RecentCleared, valid, all); len(got) != 2 {
		t.Errorf("从未连接应列全部，实际 %v", got)
	}

	// 连过之后只列最近的
	s.TouchRecent("server-1")
	if got := QuickIDs(s.RecentConnections, s.RecentCleared, valid, all); len(got) != 1 || got[0] != "server-1" {
		t.Errorf("连过后应只列最近，实际 %v", got)
	}

	// 点清空：列表必须真的空，不能兜底列全部
	s.ClearRecent()
	s.Sanitize() // updateSettings 落盘前会 Sanitize，不能把清空标记洗掉
	if got := QuickIDs(s.RecentConnections, s.RecentCleared, valid, all); len(got) != 0 {
		t.Errorf("清空后应为空，实际 %v", got)
	}

	// 重启（存盘再加载）仍为空
	p := filepath.Join(t.TempDir(), "settings.json")
	full := Default()
	full.RecentConnections = s.RecentConnections
	full.RecentCleared = s.RecentCleared
	if err := full.Save(p); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := QuickIDs(loaded.RecentConnections, loaded.RecentCleared, valid, all); len(got) != 0 {
		t.Errorf("重启后清空状态应保持为空，实际 %v", got)
	}

	// 清空后再连接：重新登记并出现
	loaded.TouchRecent("server-2")
	if loaded.RecentCleared {
		t.Error("重新连接后清空标记应解除")
	}
	if got := QuickIDs(loaded.RecentConnections, loaded.RecentCleared, valid, all); len(got) != 1 || got[0] != "server-2" {
		t.Errorf("清空后再连接应重新出现，实际 %v", got)
	}
}

func TestCloseConnWindowDefault(t *testing.T) {
	if !Default().CloseConnAfterConnect() {
		t.Fatal("默认应连接后关闭窗口")
	}
	p := filepath.Join(t.TempDir(), "settings.json")
	// 旧设置没有这一项：算勾选
	if err := os.WriteFile(p, []byte(`{"theme":"system"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil || !s.CloseConnAfterConnect() {
		t.Fatalf("旧设置应默认勾选: %+v %v", s, err)
	}
	off := false
	s.CloseConnWindow = &off
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	s, err = Load(p)
	if err != nil || s.CloseConnAfterConnect() {
		t.Fatalf("取消勾选应存住: %+v %v", s, err)
	}
}

// 旧 confirmClose 迁移：两项同值；新字段写了以新值为准；写回不再带旧字段。
func TestConfirmCloseMigration(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	os.WriteFile(p, []byte(`{"confirmClose":true}`), 0o600)
	s, err := Load(p)
	if err != nil || !s.ConfirmCloseWindow || !s.ConfirmCloseSession {
		t.Fatalf("旧值迁移 = %+v err=%v", s, err)
	}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if string(data) == "" || contains(string(data), `"confirmClose":`) {
		t.Errorf("写回应去掉旧字段: %s", data)
	}
	os.WriteFile(p, []byte(`{"confirmClose":true,"confirmCloseSession":false}`), 0o600)
	s, err = Load(p)
	if err != nil || !s.ConfirmCloseWindow || s.ConfirmCloseSession {
		t.Errorf("新字段优先 = %+v err=%v", s, err)
	}
	os.WriteFile(p, []byte(`{"autoSelectTab":false,"schemeFollowAppearance":true}`), 0o600)
	s, err = Load(p)
	if err != nil || s.AutoSelectTab || !s.SchemeFollowAppearance {
		t.Errorf("新开关 = %+v err=%v", s, err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// 编辑器窗口大小：没存过用默认 900×640，存过按存的，太小钳到下限；
// 落盘后能读回。
func TestEditorSizePersist(t *testing.T) {
	if w, h := EditorSize(0, 0); w != 900 || h != 640 {
		t.Errorf("默认编辑器大小 = %dx%d", w, h)
	}
	if w, h := EditorSize(1200, 800); w != 1200 || h != 800 {
		t.Errorf("保存的编辑器大小 = %dx%d", w, h)
	}
	if w, h := EditorSize(100, 100); w != 480 || h != 320 {
		t.Errorf("太小应钳到下限 = %dx%d", w, h)
	}
	p := filepath.Join(t.TempDir(), "settings.json")
	s := Default()
	s.EditorWidth, s.EditorHeight = 1200, 800
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || got.EditorWidth != 1200 || got.EditorHeight != 800 {
		t.Errorf("读回编辑器大小 = %dx%d err=%v", got.EditorWidth, got.EditorHeight, err)
	}
}

// 下载默认目录是桌面下的 LiteShell 文件夹；旧设置没这项自动用默认，
// 明确留空（每次弹窗选）保持留空。
func TestDefaultDownloadDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("无 home 目录")
	}
	want := filepath.Join(home, "Desktop", "LiteShell")
	if got := Default().DownloadDir; got != want {
		t.Errorf("默认下载目录 = %q, want %q", got, want)
	}
	p := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(p, []byte(`{}`), 0o600)
	s, err := Load(p)
	if err != nil || s.DownloadDir != want {
		t.Errorf("旧设置应补默认下载目录 = %q err=%v", s.DownloadDir, err)
	}
	os.WriteFile(p, []byte(`{"downloadDir":""}`), 0o600)
	s, err = Load(p)
	if err != nil || s.DownloadDir != "" {
		t.Errorf("明确留空应保持每次弹窗选 = %q err=%v", s.DownloadDir, err)
	}
	// 留空落盘后读回仍是留空，不被默认顶掉。
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	s, err = Load(p)
	if err != nil || s.DownloadDir != "" {
		t.Errorf("留空往返 = %q err=%v", s.DownloadDir, err)
	}
}
