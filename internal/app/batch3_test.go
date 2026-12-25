package app

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/cmdhist"
	"github.com/Abcd789JK/liteshell/internal/commands"
	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo/ui"
)

// U1：断开/重连中/无标签时回车不清空、不写历史，输入保留。
func TestSendInputDisconnectedKeepsInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		tab  *tab
	}{
		{"已断开", func() *tab { tb := fakeExitedTab(); tb.term = nil; return tb }()},
		{"重连中", func() *tab {
			tb := fakeExitedTab()
			tb.ensureReconnectSignals()
			tb.reconnecting.Set(true)
			return tb
		}()},
		{"无标签", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t)
			hist, err := cmdhist.Load(filepath.Join(t.TempDir(), "history.json"))
			if err != nil {
				t.Fatal(err)
			}
			a.cmdHist = hist
			if tc.tab != nil {
				a.tabs.Set([]*tab{tc.tab})
				a.activeTab.Set(tc.tab.id)
			}
			a.cmdInput.Set("systemctl restart nginx")
			a.sendInput()
			if got := a.cmdInput.Peek(); got != "systemctl restart nginx" {
				t.Errorf("输入应保留，实得 %q", got)
			}
			if n := len(hist.List()); n != 0 {
				t.Errorf("不应写历史，实得 %d 条 %v", n, hist.List())
			}
		})
	}
}

// U1：断开时快捷命令不发送，带 ⚠️ 的不先弹确认。
func TestSendQuickDisconnectedNoConfirm(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.sendQuick(commands.Command{Name: "⚠️ 清理日志", Command: "rm -rf /var/log/*"})
	if a.confirmOpen.Peek() {
		t.Error("断开时不应先弹危险确认再吞掉")
	}
	a.sendQuick(commands.Command{Name: "清屏", Command: "clear"})
	if a.confirmOpen.Peek() {
		t.Error("普通命令不应弹确认")
	}
}

// U1：断开时命令框占位与命令页提示说明不可发送。
func TestDisconnectedSendHints(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	if got := cmdPlaceholder(tb); got != "已断开，重新连接后可发送" {
		t.Errorf("命令框占位应提示已断开，实得 %q", got)
	}
	a.cmdGroupsSig.Set([]commands.Group{{Name: "常用",
		Commands: []commands.Command{{Name: "清屏", Command: "clear"}}}})
	tt2 := ui.NewTester(a.commandsPane, 900, 420)
	tt2.Frame()
	tt2.Frame()
	if !tt2.HasText("已断开，重新连接后可发送，右键可编辑") {
		t.Errorf("命令页应提示已断开，现有 %v", tt2.Texts())
	}
	tt2.Close()
}

// U2：文件页空状态按 fileMsg 分四态，断开给重新连接、错误给重试。
func TestFilesPaneEmptyStates(t *testing.T) {
	cases := []struct {
		msg  string
		want []string
	}{
		{"未连接", []string{"未连接"}},
		{"已断开", []string{"已断开", "重新连接"}},
		{"连接 SFTP…", []string{"连接 SFTP…"}},
		{"加载中…", []string{"加载中…"}},
		{"打不开 data，点刷新重试", []string{"打不开 data，点刷新重试", "重试"}},
	}
	for _, tc := range cases {
		t.Run(tc.msg, func(t *testing.T) {
			a := fakeApp(t)
			tb := fakeExitedTab()
			a.tabs.Set([]*tab{tb})
			a.activeTab.Set(tb.id)
			a.fileReady.Set(false)
			a.fileMsg.Set(tc.msg)
			tt := ui.NewTester(a.filesPane, 900, 420)
			tt.Frame()
			tt.Frame()
			for _, want := range tc.want {
				if !tt.HasText(want) {
					t.Errorf("空状态缺 %q，现有 %v", want, tt.Texts())
				}
			}
			tt.Close()
		})
	}
}

// U2：SFTP 建不起来时 showFiles 显示错误且不再自动重试建连接。
func TestShowFilesErrorDoesNotAutoRetry(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false),
		fileErr: "打不开 data，点刷新重试"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	var builds atomic.Int64
	old := buildFilesClient
	buildFilesClient = func(snap sessSnap) (*files.Client, string, error) {
		builds.Add(1)
		runSyncMain(func() { tb.exited.Set(true) }) // 同上，且 Signal 只在主线程锁内写
		return nil, "", fmt.Errorf("sftp down")
	}
	defer func() { buildFilesClient = old }()
	a.showFiles()
	if a.fileReady.Peek() {
		t.Error("无 SFTP 客户端不应 ready")
	}
	if got := a.fileMsg.Peek(); got != tb.fileErr {
		t.Errorf("应显示错误文案，实得 %q", got)
	}
	deadline := time.Now().Add(300 * time.Millisecond)
	for builds.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if builds.Load() != 0 {
		t.Errorf("错误态不应自动重试建 SFTP，实得 %d 次", builds.Load())
	}
}

// U3：断开后监控缓存上屏必须带已断开标注，服务数据同理不裸奔。
func TestShowMonCacheDisconnectedAnnotated(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	tb.host = "192.0.2.10"
	tb.monCache = &monView{host: tb.host, hasData: true, cpuPct: 42, cpuKnown: true,
		services: []monitor.Service{{Name: "nginx.service", State: "running"}}}
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.showMonCache()
	v := a.monData.Peek()
	if v == nil || v.status == "" {
		t.Fatalf("断开态旧数据必须带状态标注，实得 %+v", v)
	}
	if v.hasData && v.status != "已断开，显示断开前数据" {
		t.Errorf("保留旧数据时状态应说明是断开前数据，实得 %q", v.status)
	}
	// 服务页签：旧服务列表出现时必须同时有已断开标注。
	tt := ui.NewTester(a.servicesPane, 900, 420)
	tt.Frame()
	tt.Frame()
	if tt.HasText("nginx.service") && !tt.HasText("已断开，显示断开前数据") {
		t.Errorf("服务页旧数据无断开标注，现有 %v", tt.Texts())
	}
	tt.Close()
}

// U5：表单弹窗初始焦点在第一个输入框，危险确认保持取消。
func TestDialogInitialFocus(t *testing.T) {
	cases := []struct {
		name  string
		view  func(a *app) func()
		open  func(a *app)
		focus string
	}{
		{"新建命令", func(a *app) func() { return a.view },
			func(a *app) { a.cmdFormOpen.Set(true) }, "命令名称"},
		{"新建分类", func(a *app) func() { return a.view },
			func(a *app) { a.groupFormOpen.Set(true) }, "分类名"},
		{"重命名文件", func(a *app) func() { return a.view },
			func(a *app) { a.nameMode = "rename"; a.nameInput.Set("old.txt"); a.nameOpen.Set(true) }, "名称"},
		{"改权限", func(a *app) func() { return a.view },
			func(a *app) { a.chmodOpen.Set(true) }, "所有者读取"},
		{"删除文件确认", func(a *app) func() { return a.view },
			func(a *app) { a.delFileOpen.Set(true) }, "取消"},
		{"快速删除确认", func(a *app) func() { return a.view },
			func(a *app) { a.rmOpen.Set(true) }, "取消"},
		{"系统信息", func(a *app) func() { return a.view },
			func(a *app) { a.sysInfoOpen.Set(true) }, "关闭"},
		{"连接表单", func(a *app) func() { return a.connWindowView },
			func(a *app) { a.formOpen.Set(true) }, "名称"},
		{"新建文件夹", func(a *app) func() { return a.connWindowView },
			func(a *app) { a.folderFormOpen.Set(true) }, "文件夹名"},
		{"添加隧道", func(a *app) func() { return a.connWindowView },
			func(a *app) { a.fwdEditOpen.Set(true) }, "监听地址"},
		{"新建密钥", func(a *app) func() { return a.keyWindowView },
			func(a *app) { a.keyFormOpen.Set(true) }, "密钥名称"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := fakeApp(t)
			tc.open(a)
			tt := ui.NewTester(tc.view(a), 1100, 800)
			tt.Frame()
			tt.Frame()
			if !tt.Focused(tc.focus) {
				t.Errorf("初始焦点应在 %q，现有文案 %v", tc.focus, tt.Texts())
			}
			tt.Close()
		})
	}
}

// U6：数千子目录时目录树只建有界行数元素。
func TestTreePaneVirtualized(t *testing.T) {
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false), fileDir: "/"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	tb.tree = dirtree.New(true)
	names := make([]string, 5000)
	for i := range names {
		names[i] = fmt.Sprintf("dir%04d", i)
	}
	tb.tree.SetChildren("/", names)
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	tt := ui.NewTester(a.treePane, 240, 400)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("dir0000") {
		t.Errorf("应显示首行，现有 %v", tt.Texts())
	}
	if tt.HasText("dir4999") {
		t.Error("视口外行不应建元素")
	}
	if made := tt.Stats().Made; made > 800 {
		t.Errorf("5000 行树建了 %d 个节点，应有界（虚拟化）", made)
	}
	tt.Close()
}

// 目录树鼠标滚轮能滚动（真机反馈滑不动）：精确滚动与滚轮刻度都验。
func TestTreePaneWheelScrolls(t *testing.T) {
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false), fileDir: "/"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	tb.tree = dirtree.New(true)
	names := make([]string, 5000)
	for i := range names {
		names[i] = fmt.Sprintf("dir%04d", i)
	}
	tb.tree.SetChildren("/", names)
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	tt := ui.NewTester(a.treePane, 240, 400)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("dir0000") {
		t.Fatalf("初始应显示首行，现有 %v", tt.Texts())
	}
	// 滚轮刻度（非精确）：向下滚数格。
	for i := 0; i < 5; i++ {
		tt.SendScroll(ui.Point{X: 120, Y: 200}, ui.ScrollEvent{DY: 100})
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	if a.treeScroll.Y() <= 0 {
		t.Errorf("滚轮后 treeScroll.Y 应 > 0，实得 %v，现有 %v", a.treeScroll.Y(), tt.Texts())
	}
	if tt.HasText("dir0000") {
		t.Errorf("滚轮后首行应滚出视口，现有 %v", tt.Texts())
	}
	tt.Close()
}

// 点目录树前面的展开箭头只展开/收起，不把那一行变成选中态；
// 选中态只跟当前目录（点名字跳转）走。
func TestTreeArrowClickDoesNotSelect(t *testing.T) {
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false), fileDir: "/root/.minis-bot"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	tb.tree = dirtree.New(true)
	tb.tree.SetChildren("/", []string{"root", "sys"})
	tb.tree.SetChildren("/root", []string{".minis-bot"})
	tb.tree.SetChildren("/sys", []string{"block"})
	tb.tree.EnsureAncestors("/root/.minis-bot")
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.filePath.Set("/root/.minis-bot")
	tt := ui.NewTester(a.treePane, 240, 400)
	tt.Frame()
	tt.Frame()
	a.treeCursor.Set("/root/.minis-bot")
	if err := tt.Click("展开/收起 /sys"); err != nil {
		t.Fatalf("点 sys 箭头失败: %v，现有 %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("block") {
		t.Errorf("点箭头应展开 sys，现有 %v", tt.Texts())
	}
	if got := a.treeCursor.Peek(); got != "/root/.minis-bot" {
		t.Errorf("点箭头不应改变选中态，treeCursor=%q", got)
	}
	tt.Close()
}

// 目录树建树后不切标签就显示：先渲染时树未建（不能说未连接），
// syncTree 建树后同一面板立即出树行。真机反馈：文件表已列出、树停在未连接。
func TestTreePaneShowsAfterSyncTree(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false), fileDir: "/root"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	old := buildFilesClient
	buildFilesClient = func(snap sessSnap) (*files.Client, string, error) {
		return nil, "", fmt.Errorf("stub")
	}
	defer func() { buildFilesClient = old }()
	tt := ui.NewTester(a.treePane, 240, 400)
	tt.Frame()
	tt.Frame()
	if tt.HasText("未连接") {
		t.Errorf("已连接只是树未建，不应显示未连接，现有 %v", tt.Texts())
	}
	runSyncMain(func() { a.syncTree(tb) })
	// 后台加载回写经 runSyncMain 串行化；先等它收尾再渲染，
	// 否则测试主线程与后台回写同时碰 Signal（真主线程不会）。
	waitFor(t, "树子目录加载收尾", func() bool { return len(a.treeLoading) == 0 })
	tt.Frame()
	tt.Frame()
	if tb.tree == nil {
		t.Fatal("syncTree 应建树")
	}
	if !tt.HasText("/") {
		t.Errorf("建树后应显示树行，现有 %v", tt.Texts())
	}
	if tt.HasText("未连接") {
		t.Errorf("建树后不应再显示未连接，现有 %v", tt.Texts())
	}
	tt.Close()
}

// U6：目录树键盘移动/展开/回父级/回车纯逻辑。
func TestTreeKeyMove(t *testing.T) {
	rows := []dirtree.Row{
		{Path: "/", Name: "/", Depth: 0, Expanded: true},
		{Path: "/etc", Name: "etc", Depth: 1, Expanded: true},
		{Path: "/etc/ssh", Name: "ssh", Depth: 2},
		{Path: "/home", Name: "home", Depth: 1},
		{Path: "/var", Name: "var", Depth: 1},
	}
	cases := []struct {
		cur  string
		key  ui.Key
		next string
		act  treeAct
	}{
		{"/etc", ui.KeyDown, "/etc/ssh", treeActNone},
		{"/etc/ssh", ui.KeyUp, "/etc", treeActNone},
		{"/", ui.KeyUp, "/", treeActNone},
		{"/var", ui.KeyDown, "/var", treeActNone},
		{"/var", ui.KeyHome, "/", treeActNone},
		{"/etc", ui.KeyEnd, "/var", treeActNone},
		{"/home", ui.KeyRight, "/home", treeActToggle},
		{"/etc", ui.KeyRight, "/etc/ssh", treeActNone},
		{"/etc", ui.KeyLeft, "/etc", treeActToggle},
		{"/etc/ssh", ui.KeyLeft, "/etc", treeActNone},
		{"/home", ui.KeyEnter, "/home", treeActOpen},
		{"", ui.KeyDown, "/", treeActNone},
		{"", ui.KeyUp, "/var", treeActNone},
	}
	for _, tc := range cases {
		next, act, handled := treeKeyMove(rows, tc.cur, tc.key)
		if !handled || next != tc.next || act != tc.act {
			t.Errorf("cur=%q key=%v: 得 (%q,%d,%v)，want (%q,%d,true)",
				tc.cur, tc.key, next, act, handled, tc.next, tc.act)
		}
	}
	if _, _, handled := treeKeyMove(rows, "/etc", ui.KeyTab); handled {
		t.Error("Tab 不应被目录树吞掉")
	}
	if _, _, handled := treeKeyMove(nil, "", ui.KeyDown); handled {
		t.Error("空树不应吞键")
	}
}

// U5：重命名打开即全选原名，打字直接替换。
func TestRenameSelectsAll(t *testing.T) {
	a := fakeApp(t)
	a.nameMode = "rename"
	a.nameInput.Set("old.txt")
	a.nameOpen.Set(true)
	tt := ui.NewTester(a.view, 1100, 800)
	tt.Frame()
	tt.Frame()
	if !tt.Focused("名称") {
		t.Fatal("重命名输入框应有焦点")
	}
	tt.Type("new.txt")
	tt.Frame()
	if got := a.nameInput.Peek(); got != "new.txt" {
		t.Errorf("全选后打字应替换原名，实得 %q", got)
	}
	tt.Close()
}

// U7：进度刷新全局节流合并，尾随保证刷到，终态立即刷且取消尾随。
func TestTransferRefresherCoalesces(t *testing.T) {
	now := time.Unix(1000, 0)
	var timers []func()
	flushes := 0
	r := newTransferRefresher(250*time.Millisecond, func() { flushes++ })
	r.now = func() time.Time { return now }
	r.after = func(d time.Duration, fn func()) { timers = append(timers, fn) }
	r.progress()
	if flushes != 1 {
		t.Fatalf("首刷应立即，实得 %d", flushes)
	}
	now = now.Add(50 * time.Millisecond)
	for i := 0; i < 8; i++ { // 8 条并行传输同窗进度
		r.progress()
	}
	if flushes != 1 || len(timers) != 1 {
		t.Fatalf("窗口内应合并为一次尾随，flushes=%d timers=%d", flushes, len(timers))
	}
	now = now.Add(200 * time.Millisecond)
	timers[0]()
	if flushes != 2 {
		t.Fatalf("尾随应刷到最终状态，实得 %d", flushes)
	}
	now = now.Add(10 * time.Millisecond)
	r.progress() // 新窗口内，先挂尾随
	r.immediate()
	if flushes != 3 {
		t.Fatalf("终态应立即刷，实得 %d", flushes)
	}
	for _, fn := range timers[1:] {
		fn()
	}
	if flushes != 3 {
		t.Fatalf("终态后尾随应取消，实得 %d", flushes)
	}
}

// U7：不在传输页只更新角标不重建列表，切到传输页补刷列表。
func TestRefreshTransfersBadgeWithoutList(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	a.bottomTab.Set(bottomFiles)
	a.transferList.Set(nil)
	a.transfers.StartQueued(transfers.Upload, "a.zip", "/tmp/a.zip", "/root/a.zip", 10)
	a.refreshTransfers()
	if got := a.transferBadge.Peek(); got != 1 {
		t.Errorf("角标应为 1，实得 %d", got)
	}
	if n := len(a.transferList.Peek()); n != 0 {
		t.Errorf("不在传输页不应重建列表，实得 %d 条", n)
	}
	tt := ui.NewTester(a.bottomPane, 1100, 420)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("传输"); err != nil {
		t.Fatalf("点传输页签失败: %v", err)
	}
	tt.Frame()
	if n := len(a.transferList.Peek()); n != 1 {
		t.Errorf("切到传输页应补刷列表，实得 %d 条", n)
	}
	tt.Close()
}

// U6：容器键盘集成：聚焦目录树后方向键移游标；箭头上回车只展开不跳转。
// 帧渲染/按键/读数都在主线程锁内（真机同在主线程），与展开触发的
// 后台加载失败回写串行化；最后等回写收尾，不留 goroutine 给下个用例。
func TestTreeKeyboardIntegration(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false), fileDir: "/etc"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	tb.tree = dirtree.New(true)
	tb.tree.SetChildren("/", []string{"etc", "home", "var"})
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.filePath.Set("/etc")
	var builds atomic.Int64
	old := buildFilesClient
	buildFilesClient = func(snap sessSnap) (*files.Client, string, error) {
		builds.Add(1)
		return nil, "", fmt.Errorf("stub")
	}
	defer func() { buildFilesClient = old }()
	tt := ui.NewTester(a.treePane, 240, 400)
	runSyncMain(func() {
		tt.Frame()
		tt.Frame()
		if err := tt.Focus("目录树"); err != nil {
			t.Fatalf("目录树容器应可聚焦: %v", err)
		}
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if got := a.treeCursor.Peek(); got != "/home" {
			t.Errorf("下键游标应从当前目录 /etc 移到 /home，实得 %q", got)
		}
		tt.Key(0, ui.KeyUp)
		tt.Frame()
		if got := a.treeCursor.Peek(); got != "/etc" {
			t.Errorf("上键游标应回 /etc，实得 %q", got)
		}
	})
	// 箭头聚焦回车：只展开/收起，不触发跳转列目录。
	runSyncMain(func() {
		if err := tt.Focus("展开/收起 /home"); err != nil {
			t.Fatalf("箭头应可聚焦: %v", err)
		}
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if got := a.treeCursor.Peek(); got != "/home" {
			t.Errorf("箭头回车应展开 /home 而非跳转，游标实得 %q", got)
		}
		if tb.fileDir != "/etc" {
			t.Errorf("箭头回车不应跳转，fileDir 实得 %q", tb.fileDir)
		}
		expanded := false
		for _, r := range tb.tree.Rows() {
			if r.Path == "/home" {
				expanded = r.Expanded
			}
		}
		if !expanded {
			t.Error("箭头回车应展开 /home")
		}
	})
	runSyncMain(func() {
		if err := tt.Focus("展开/收起 /var"); err != nil {
			t.Fatalf("箭头应可聚焦: %v", err)
		}
		tt.Key(0, ui.KeySpace)
		tt.Frame()
		expanded := false
		for _, r := range tb.tree.Rows() {
			if r.Path == "/var" {
				expanded = r.Expanded
			}
		}
		if !expanded {
			t.Error("箭头空格应展开 /var（且只展开一次）")
		}
	})
	waitFor(t, "展开加载子目录并收尾", func() bool {
		return builds.Load() >= 2 && len(a.treeLoading) == 0
	})
	if builds.Load() < 2 {
		t.Errorf("展开应加载子目录，建 SFTP 实得 %d 次", builds.Load())
	}
	tt.Close()
}

// U6：切到深目录标签时树滚到当前目录行。
func TestTreeScrollsToCurrent(t *testing.T) {
	a := fakeApp(t)
	tb := &tab{id: "t1", connID: "c1", exited: ui.NewSignal(false), fileDir: "/dir4999"}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	tb.tree = dirtree.New(true)
	names := make([]string, 5000)
	for i := range names {
		names[i] = fmt.Sprintf("dir%04d", i)
	}
	tb.tree.SetChildren("/", names)
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.filePath.Set("/dir4999")
	tt := ui.NewTester(a.treePane, 240, 400)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("dir4999") {
		t.Errorf("当前目录行应滚入视口，现有 %v", tt.Texts())
	}
	tt.Close()
}
