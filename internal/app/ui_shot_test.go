package app

// 无头 UI 截图测试：用 MyGo ui.NewTester 渲染各面板，断言画面非空、
// 关键文案在场；设 LITESHELL_SHOT_DIR 时把 PNG 写到该目录人工看图。

import (
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/cmdhist"
	"github.com/Abcd789JK/liteshell/internal/commands"
	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/knownhosts"
	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/Abcd789JK/liteshell/internal/update"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// fakeHist 造一条起伏的历史序列（截图看细线密度），峰值正好 peak。
func fakeHist(peak, phase float64, n int) []float64 {
	vals := make([]float64, n)
	for i := range vals {
		f := 0.35 + 0.3*float64((i*7+int(phase*10))%10)/10
		if i%9 == 4 {
			f = 0.85
		}
		vals[i] = peak * f
	}
	vals[n/2] = peak
	return vals
}

// fakeLatHist 延迟序列：40 上下小抖，一次 60 峰值，末值 42。
func fakeLatHist() []float64 {
	vals := make([]float64, 30)
	for i := range vals {
		vals[i] = 40 + float64((i*3)%7)
	}
	vals[17] = 60
	vals[29] = 42
	return vals
}

// fakeTimes 造 30 个采样时刻（2 秒一格，末点固定时刻方便截图断言）。
func fakeTimes(n int) []time.Time {
	end := time.Date(2026, 12, 20, 11, 20, 0, 0, time.Local)
	out := make([]time.Time, n)
	for i := range out {
		out[i] = end.Add(-time.Duration(n-1-i) * 2 * time.Second)
	}
	return out
}

// fakeApp 造一份假数据 app：地址用保留段，不碰真实配置与钥匙串。
func fakeApp(t *testing.T) *app {
	t.Helper()
	cfg := &store.Config{
		Groups: []string{"servers"},
		Connections: []store.Connection{
			{ID: "c1", Name: "server-1", Group: "servers", Host: "192.0.2.10", Port: 22, User: "root", Auth: "password", Note: "示例一"},
			{ID: "c2", Name: "server-2", Group: "servers", Host: "192.0.2.20", Port: 22, User: "root", Auth: "password"},
			{ID: "c3", Name: "server-3", Host: "192.0.2.30", Port: 2200, User: "user", Auth: "key", Note: "示例三"},
		},
	}
	set := settings.Default()
	set.RecentConnections = []string{"c1", "c3"}
	a := newApp(filepath.Join(t.TempDir(), "config.json"), cfg,
		&knownhosts.Store{}, set, filepath.Join(t.TempDir(), "settings.json"), false)
	a.licenseText = "LiteShell（MIT）\n\nMIT License\n\n示例许可全文。\n\n# 第三方许可\n\n示例第三方许可全文。"
	a.expandedGroups["servers"] = true
	a.monData.Set(&monView{
		host: "192.0.2.10", uptime: "4 天", load: [3]float64{0.12, 0.08, 0.03}, hasData: true,
		cpuPct: 23, cpuKnown: true, memPct: 41, memText: "193M/470M",
		swapPct: 0, swapText: "0/0",
		procs: []monitor.Proc{
			{PID: 812, Name: "worker", RSSKB: 51200, CPU: 3.2},
			{PID: 401, Name: "sshd", RSSKB: 9216, CPU: 0.4},
			{PID: 1, Name: "systemd", RSSKB: 12288, CPU: 0.1},
		},
		iface: "eth0", ifaces: []monitor.IfaceRate{{Name: "lo", RxPerSec: 900000, TxPerSec: 900000}, {Name: "eth0", RxPerSec: 128000, TxPerSec: 64000}}, rxRate: 128000, txRate: 64000, rateKnown: true,
		netRx: fakeHist(128000, 0.9, 30), netTx: fakeHist(64000, 2.1, 30),
		netMax: 128000, latencyMs: 42, latKnown: true,
		latHist: fakeLatHist(), latMax: 60,
		netTimes: fakeTimes(30), latTimes: fakeTimes(30),
		disks: []monitor.Disk{
			{Mount: "/", TotalKB: 5140000, UsedKB: 2600000, AvailKB: 2540000},
			{Mount: "/dev", TotalKB: 228000, AvailKB: 228000},
			{Mount: "/dev/shm", TotalKB: 8000000, AvailKB: 7900000},
			{Mount: "/run", TotalKB: 46000, UsedKB: 1200, AvailKB: 44800},
			{Mount: "/run/lock", TotalKB: 5120, AvailKB: 5120},
			{Mount: "/sys/fs/cgroup", TotalKB: 8000000, AvailKB: 8000000},
			{Mount: "/var/lib/docker/overlay2/abc/merged", TotalKB: 5140000, UsedKB: 2600000, AvailKB: 2540000},
			{Mount: "/boot", TotalKB: 1000000, UsedKB: 200000, AvailKB: 800000},
			{Mount: "/home", TotalKB: 20000000, UsedKB: 5000000, AvailKB: 15000000},
			{Mount: "/tmp", TotalKB: 8000000, UsedKB: 100000, AvailKB: 7900000},
			{Mount: "/mnt/data", TotalKB: 100000000, UsedKB: 90000000, AvailKB: 10000000},
			{Mount: "/mnt/backup", TotalKB: 200000000, UsedKB: 50000000, AvailKB: 150000000},
			{Mount: "/proc/sys/kernel/random/boot_id", TotalKB: 10240, AvailKB: 10240},
			{Mount: "/dev/pts", TotalKB: 0, AvailKB: 0},
			{Mount: "/run/user/1000", TotalKB: 1600000, AvailKB: 1600000},
			{Mount: "/snap/core", TotalKB: 100000, UsedKB: 100000, AvailKB: 0},
		},
	})
	a.monIfaces.Set([]string{"lo", "eth0"})
	a.fileReady.Set(true)
	a.filePath.Set("/root")
	a.fileMsg.Set("")
	a.fileList.Set([]files.Entry{
		{Name: "app", IsDir: true, ModTime: time.Now(), Mode: 0o755 | os.ModeDir},
		{Name: "config.yaml", Size: 8192, ModTime: time.Now(), Mode: 0o644},
		{Name: "install.sh", Size: 45056, ModTime: time.Now(), Mode: 0o755},
		{Name: "backup.tar.gz", Size: 1048576, ModTime: time.Now(), Mode: 0o600},
		{Name: "photo.png", Size: 204800, ModTime: time.Now(), Mode: 0o644},
		{Name: "notes.md", Size: 1024, ModTime: time.Now(), Mode: 0o644},
	})
	return a
}

// skipUIShot 截图/像素布局测试在 Windows/macOS CI 跳过（字体度量不同，
// 像素断言只在 Linux 验）；核心逻辑测试三平台都跑。
func skipUIShot(t *testing.T) {
	t.Helper()
	if os.Getenv("LITESHELL_SKIP_UI_SHOT") == "1" {
		t.Skip("LITESHELL_SKIP_UI_SHOT=1，跳过截图/像素布局测试")
	}
}

// shot 渲染一帧、断言非空并按需存图。
func shot(t *testing.T, name string, view func(), w, h float32, wantTexts ...string) {
	shotDark(t, name, view, w, h, false, wantTexts...)
}

// shotDark 同 shot，可深色渲染（二级窗口深色自查）。
func shotDark(t *testing.T, name string, view func(), w, h float32, dark bool, wantTexts ...string) {
	t.Helper()
	tt := ui.NewTesterWith(view, w, h, ui.TesterOptions{Dark: dark})
	defer tt.Close()
	tt.Frame()
	tt.Frame() // 第二帧让滚动/箭头显隐后的布局稳定下来
	img := tt.Image()
	if img == nil || img.Bounds().Dx() == 0 {
		t.Fatalf("%s: 渲染结果为空", name)
	}
	// 步长 3 细采样：空状态这类少色画面，文字笔画不被采样漏掉。
	colors := map[[4]uint8]bool{}
	for y := 0; y < img.Bounds().Dy(); y += 3 {
		for x := 0; x < img.Bounds().Dx(); x += 3 {
			c := img.RGBAAt(x, y)
			colors[[4]uint8{c.R, c.G, c.B, c.A}] = true
		}
	}
	if len(colors) < 8 {
		t.Fatalf("%s: 画面近乎纯色（%d 色），疑似没画出来", name, len(colors))
	}
	for _, s := range wantTexts {
		if !tt.HasText(s) {
			t.Errorf("%s: 缺文案 %q，现有 %v", name, s, tt.Texts())
		}
	}
	if dir := os.Getenv("LITESHELL_SHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}

// saveTesterShot 把已渲染的 Tester 画面存 PNG（右键菜单这类要先交互的场景）。
func saveTesterShot(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := os.Getenv("LITESHELL_SHOT_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// menuHas 断言右键菜单里有这些项。
func menuHas(t *testing.T, tt *ui.Tester, want ...string) {
	t.Helper()
	items := tt.Menu()
	joined := strings.Join(items, "|")
	for _, w := range want {
		if !strings.Contains(joined, w) {
			t.Errorf("菜单缺 %q，现有 %v", w, items)
		}
	}
}

func TestUIShots(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	// 五档窗口尺寸：三栏按默认比例公式摆，逐张看裁切/折行/遮挡。
	for _, sz := range [][2]int{{900, 560}, {1280, 800}, {1440, 900}, {1920, 1080}, {2560, 1440}} {
		left, bottom, tree := settings.DefaultLayout(sz[0], sz[1])
		a.leftW.Set(left)
		a.sftpH.Set(bottom)
		a.treeW.Set(tree)
		shot(t, "main-"+strconv.Itoa(sz[0])+"x"+strconv.Itoa(sz[1]), a.view,
			float32(sz[0]), float32(sz[1]), "系统信息", "快速连接", "连接管理")
	}
	d := settings.Default().Window
	a.leftW.Set(d.LeftW)
	a.sftpH.Set(d.BottomH)
	a.treeW.Set(d.TreeW)
	shot(t, "main", a.view, 1280, 820, "系统信息", "快速连接", "设置")
	// 未连接整窗：底栏页签条与内容区全部不存在，快速连接占满。
	{
		tt := ui.NewTester(a.view, 1280, 820)
		tt.Frame()
		tt.Frame()
		mgr := 0
		for _, txt := range tt.Texts() {
			if txt == "文件" || txt == "传输" || txt == "命令" {
				t.Errorf("未连接整窗不应显示底栏文案 %q", txt)
			}
			if txt == "连接管理" {
				mgr++
			}
		}
		// 左上按钮藏了，只剩快速连接标题行右侧一个入口（靠右不在左上）。
		if mgr != 1 {
			t.Errorf("未连接时连接管理入口应只有标题行一个，实际 %d 个", mgr)
		}
		if r, ok := tt.Find("连接管理"); !ok || r.X < 800 {
			t.Errorf("未连接时连接管理应在标题行右侧，rect=%v ok=%v", r, ok)
		}
		tt.Close()
	}
	// 保存布局 244+200 在 900 窗口：组合约束钳回，文件表全列可见。
	a.leftW.Set(244)
	a.treeW.Set(200)
	a.clampLayoutFor(900)
	a.tabs.Set([]*tab{{id: "tn", title: "server-1", host: "192.0.2.10", exited: ui.NewSignal(false)}})
	shot(t, "main-narrow", a.view, 900, 600, "系统信息", "文件名", "大小", "类型", "修改时间", "权限", "用户组", "config.yaml")
	a.tabs.Set(nil)
	if a.leftW.Peek()+a.treeW.Peek() > 900-504 {
		t.Errorf("900 窗口监控+目录树应钳到 %v 内，实测 %v+%v", 900-504, a.leftW.Peek(), a.treeW.Peek())
	}
	shot(t, "connwin", a.connWindowView, 980, 640, "新建连接", "密钥管理", "名称", "主机")
	// 连接表单跳板+代理+转发区：编辑带跳板、代理与两条转发规则的连接。
	{
		c := a.cfg.Connections[1]
		c.JumpID = "c1"
		c.ProxyType, c.ProxyHost, c.ProxyPort, c.ProxyUser = store.ProxySocks5, "127.0.0.1", 7890, "pu"
		c.Forwards = []store.ForwardRule{
			{Type: store.ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: 8080, TargetAddr: "127.0.0.1", TargetPort: 80},
			{Type: store.ForwardDynamic, ListenAddr: "127.0.0.1", ListenPort: 1080, Disabled: true},
		}
		a.openForm(&c, "")
		shot(t, "conn-form", a.connWindowView, 980, 900, "连接", "代理", "隧道", "常规", "名称", "文件夹", "主机", "端口", "备注", "认证", "认证方法", "用户名", "密码", "保存在系统凭据库", "保存")
		a.fGroupSel.Set(formGroupNew)
		shot(t, "conn-form-newgroup", a.connWindowView, 980, 900, "新文件夹")
		a.fGroupSel.Set("")
		a.formPage.Set(1)
		shot(t, "conn-form-proxy", a.connWindowView, 980, 900, "代理", "类型", "SOCKS5", "地址", "端口", "用户名", "密码", "跳板机", "保存")
		a.formPage.Set(2)
		shot(t, "conn-form-tunnel", a.connWindowView, 980, 900, "隧道", "连接时启动，断开时停止。", "类型", "监听", "转发到", "启用", "本地", "动态", "127.0.0.1:8080", "127.0.0.1:80", "SOCKS 代理", "添加...", "编辑...", "移除", "修改在下次连接时生效。")
		a.openFwdEdit(0)
		shot(t, "conn-form-tunnel-edit", a.connWindowView, 980, 900, "编辑隧道", "类型", "监听地址", "监听端口", "目标主机", "目标端口", "连接时启动这条隧道", "保存")
		a.fwdEditOpen.Set(false)
		a.fwdRules = nil
		a.fwdSel.Set(-1)
		a.fwdVer.Set(a.fwdVer.Peek() + 1)
		shot(t, "conn-form-tunnel-empty", a.connWindowView, 980, 900, "隧道", "还没有隧道。", "添加...", "编辑...", "移除")
		a.formPage.Set(0)
		a.fAuth.Set(1)
		shot(t, "conn-form-key", a.connWindowView, 980, 900, "常规", "名称", "文件夹", "主机", "端口", "备注", "认证", "用户名", "私钥", "密钥管理", "保存")
		a.fAuth.Set(0)
		a.formOpen.Set(false)
	}
	// 监控列转发状态：一运行中一失败。
	{
		a.tabs.Set([]*tab{{id: "tf", title: "server-2", host: "192.0.2.20", exited: ui.NewSignal(false),
			forwards: []sshconn.ForwardStatus{
				{Rule: sshconn.ForwardRule{Type: sshconn.ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: 8080, TargetAddr: "127.0.0.1", TargetPort: 80}, Active: true},
				{Rule: sshconn.ForwardRule{Type: sshconn.ForwardDynamic, ListenAddr: "127.0.0.1", ListenPort: 1080}, Err: "监听失败"},
			}}})
		a.activeTab.Set("tf")
		shot(t, "monitor-forwards", a.monitorPane, 244, 820, "端口转发", "运行中", "失败")
		a.tabs.Set(nil)
		a.activeTab.Set("")
	}
	shot(t, "monitor", a.monitorPane, 220, 820, "系统信息", "IP - 192.0.2.10", "运行 4 天", "上行", "下行", "峰值 125K/s", "延迟", "42ms", "峰值 60ms")
	// 最小宽 200：运行/负载分两行不截断，关键文案都在。
	shot(t, "monitor-min", a.monitorPane, 200, 820, "系统信息", "运行 4 天", "负载 0.12 / 0.08 / 0.03", "eth0", "挂载路径", "已用/总量")
	// 高窗口：16 个挂载点应全展开（末行 /snap/core 在场），不内滚动、不留大片空白。
	shot(t, "main-tall", a.view, 1280, 1000, "系统信息", "/snap/core")
	shot(t, "monitor-tall", a.monitorPane, 220, 1200, "系统信息", "/snap/core")
	// 矮窗口：上面内容不被挤没，磁盘区保最小高、靠滚动看全。
	shot(t, "monitor-short", a.monitorPane, 220, 560, "系统信息", "挂载路径")
	// 网卡下拉展开：每行速率在场，面板左缘与触发框对齐。
	a.monIfaceOpen.Set(true)
	shot(t, "monitor-iface", a.view, 1280, 820, "eth0", "lo", "↑62.5K ↓125K")
	a.monIfaceOpen.Set(false)
	// 历史图悬停态：网络图第 20 点标记+浮层（时刻/下行/上行）。
	a.monHoverNet.Set(20)
	shot(t, "monitor-hover", a.monitorPane, 220, 820, "11:19:42", "下行", "上行")
	a.monHoverNet.Set(-1)
	a.monHoverLat.Set(17)
	shot(t, "monitor-hover-lat", a.monitorPane, 220, 820, "11:19:36", "延迟 60ms")
	a.monHoverLat.Set(-1)
	shot(t, "files", a.filesPane, 900, 420, "文件名", "大小", "类型", "修改时间", "权限", "用户组", "0/0", "文件夹", "YAML 文件", "搜索文件")
	// 窄窗：工具栏一排、右侧按钮不裁（跟随 cd 在场）。
	shot(t, "files-narrow", a.filesPane, 640, 420, "跟随终端目录", "上一级", "上传文件", "搜索文件")
	shot(t, "files-wide", a.filesPane, 1400, 420, "跟随终端目录", "搜索文件", "文件名", "用户组")
	{
		tt := ui.NewTester(a.filesPane, 1400, 420)
		tt.Frame()
		tt.Frame()
		name, ok1 := tt.Find("文件名")
		size, ok2 := tt.Find("大小")
		owner, ok3 := tt.Find("用户组")
		if !ok1 || !ok2 || !ok3 {
			t.Fatalf("宽窗文件表元素缺失 name=%v size=%v owner=%v", ok1, ok2, ok3)
		}
		if size.X-name.X > 420+24 {
			t.Errorf("宽窗文件名列应封顶约 420，大小列 x 偏移 %v", size.X-name.X)
		}
		if owner.X+owner.W > 1400-120 {
			t.Errorf("宽窗右列不应贴右缘，owner 右缘 %v", owner.X+owner.W)
		}
		tt.Close()
	}
	// 文件区无会话：只出居中空状态，工具栏/目录树/表头都不显示。
	a.fileReady.Set(false)
	shot(t, "files-unconnected", a.filesPane, 900, 420, "未连接")
	{
		tt := ui.NewTester(a.filesPane, 900, 420)
		tt.Frame()
		for _, gone := range []string{"远程路径", "文件名", "跟随终端目录"} {
			if tt.HasText(gone) {
				t.Errorf("文件区无会话不应显示 %q", gone)
			}
		}
		tt.Close()
	}
	a.fileReady.Set(true)
	shot(t, "files-medium", a.filesPane, 1100, 420, "跟随终端目录", "搜索文件")
	// 目录打开失败提示条：浅底一行人话+关闭钮，列表不清空。
	a.fileNotice.Set("没有权限打开 lost+found")
	a.fileNoticeDetail.Set("permission denied")
	shot(t, "files-notice", a.filesPane, 900, 420, "没有权限打开 lost+found", "关闭提示", "app")
	a.fileNotice.Set("")
	a.fileNoticeDetail.Set("")
	// 密集文件表：40 项两档宽度数一屏行数（行高 22、表头 24）。
	dense := make([]files.Entry, 0, 40)
	for i := 1; i <= 40; i++ {
		dense = append(dense, files.Entry{
			Name: "file-" + strconv.Itoa(i) + ".txt", Size: int64(i * 1024),
			ModTime: time.Now(), Mode: 0o644,
		})
	}
	savedList := a.fileList.Peek()
	a.fileList.Set(dense)
	shot(t, "files-dense-wide", a.filesPane, 1400, 420, "file-1.txt", "大小", "修改时间")
	shot(t, "files-dense-narrow", a.filesPane, 900, 420, "file-1.txt", "大小", "修改时间", "权限")
	a.fileList.Set(savedList)
	// 右键菜单三态：目录树、文件选中、空白未选中。假标签带 sess/files
	// 占位让菜单可用态成立，菜单构建不发网络请求。
	menuTab := &tab{id: "tm", title: "hk", host: "192.0.2.10",
		files:   &files.Client{},
		fileDir: "/root", fileHome: "/root", exited: ui.NewSignal(false),
		tree: dirtree.New(true)}
	menuTab.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	menuTab.tree.SetChildren("/", []string{"etc", "home", "root", "usr", "var"})
	a.tabs.Set([]*tab{menuTab})
	a.activeTab.Set("tm")
	ttTree := ui.NewTester(a.filesPane, 1400, 560)
	ttTree.Frame()
	if err := ttTree.RightClick("/etc"); err != nil {
		t.Fatalf("目录树右键失败: %v", err)
	}
	ttTree.Frame()
	menuHas(t, ttTree, "刷新", "新建文件夹", "重命名", "删除", "快速删除", "复制路径", "下载", "上传", "修改权限")
	saveTesterShot(t, "menu-tree", ttTree)
	ttTree.Close()
	ttFile := ui.NewTester(a.filesPane, 1400, 560)
	ttFile.Frame()
	if err := ttFile.RightClick("config.yaml"); err != nil {
		t.Fatalf("文件右键失败: %v", err)
	}
	ttFile.Frame()
	menuHas(t, ttFile, "刷新", "打开", "编辑", "复制", "粘贴",
		"复制路径", "下载", "上传文件", "打包传输", "新建文件",
		"重命名", "删除", "快速删除", "修改权限")
	saveTesterShot(t, "menu-file", ttFile)
	ttFile.Close()
	a.fileSel.Set("")
	ttBlank := ui.NewTester(a.filesPane, 1400, 560)
	ttBlank.Frame()
	ttBlank.RightClickAt(ui.Point{X: 900, Y: 520})
	ttBlank.Frame()
	menuHas(t, ttBlank, "刷新", "后退", "前进", "复制当前目录路径", "打包传输", "新建文件夹")
	saveTesterShot(t, "menu-blank", ttBlank)
	ttBlank.Close()
	a.tabs.Set(nil)
	a.activeTab.Set("")
	a.treeSel = ""
	// 底栏收起/展开两态：收起只留页签条，展开恢复高度。挂假标签让底栏出。
	a.tabs.Set([]*tab{{id: "tb", title: "server-1", host: "192.0.2.10", exited: ui.NewSignal(false)}})
	a.bottomHidden.Set(true)
	a.sftpH.Set(bottomBarH)
	shot(t, "main-bottom-hidden", a.view, 1440, 900, "文件", "传输", "命令", "展开底栏")
	a.bottomHidden.Set(false)
	_, bottomH, _ := a.defaultLayout()
	a.sftpH.Set(bottomH)
	shot(t, "main-bottom-shown", a.view, 1440, 900, "文件", "传输", "命令", "收起底栏")
	a.tabs.Set(nil)
	// 监控数据过期标注：保留上次数据 + 圆角提示条，不闪断开态。
	stale := *a.monData.Peek()
	stale.status, stale.stale = "数据更新失败，显示上次数据", true
	a.monData.Set(&stale)
	shot(t, "monitor-stale", a.monitorPane, 220, 820, "数据更新失败，显示上次数据", "运行 4 天")
	fresh := stale
	fresh.status, fresh.stale = "", false
	a.monData.Set(&fresh)
	// 监控未连接：居中空状态，不出满屏占位数据。
	a.monData.Set(nil)
	shot(t, "monitor-unconnected", a.monitorPane, 220, 820, "未连接")
	a.monData.Set(&fresh)
	// 搜索展开态：行内中等宽搜索框，窄窗先缩搜索框仍一排。
	a.fileSearch.Set(true)
	shot(t, "files-search", a.filesPane, 1400, 420, "关闭搜索", "跟随终端目录")
	shot(t, "files-search-narrow", a.filesPane, 900, 420, "关闭搜索", "跟随终端目录")
	a.fileSearch.Set(false)
	// 查找条打开的样子。
	a.findOpen.Set(true)
	a.findQuery.Set("error")
	a.findStatus.Set("2 / 5")
	shot(t, "findbar", a.termPane, 900, 500, "2 / 5", "关闭查找")
	a.findOpen.Set(false)
	// 命令补全下拉：命令框在终端列底部，有标签才显示，先挂一个假标签。
	shotTerm, err := terminal.New(a.termOptions())
	if err != nil {
		t.Fatal(err)
	}
	a.tabs.Set([]*tab{{id: "t1", title: "hk", host: "192.0.2.10", term: shotTerm, exited: ui.NewSignal(false)}})
	a.activeTab.Set("t1")
	a.cmdInput.Set("docker p")
	a.cmdSuggest.Set([]string{"docker ps", "docker ps -a", "docker pull"})
	// 输入时不弹补全列表：候选算了也不显示，历史走「历史」按钮。
	shot(t, "cmdtyping", a.termPane, 900, 500, "历史")
	a.cmdSuggest.Set(nil)
	a.cmdInput.Set("")
	// 历史列表弹出：命令框上方，最近在前、重复只出一次。
	hist, err := cmdhist.Load(filepath.Join(t.TempDir(), "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"ls -la /root", "systemctl status nginx", "docker ps -a",
		"journalctl -u nginx -n 50", "ls -la /root", "df -h", "free -m", "ss -tlnp"} {
		if err := hist.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	a.cmdHist = hist
	a.cmdHistSel.Set(1) // 键盘选中第二条，高亮
	a.cmdHistOpen.Set(true)
	shot(t, "cmdhistory", a.view, 1440, 900, "历史", "ss -tlnp", "ls -la /root", "systemctl status nginx")
	a.cmdHistOpen.Set(false)
	// 命令框位置：贴终端列底部、在底部面板页签上方，左缘不进监控栏。
	ttCmd := ui.NewTester(a.view, 1440, 900)
	ttCmd.Frame()
	send, ok1 := ttCmd.Find("历史")
	fileTab, ok2 := ttCmd.Find("文件")
	if !ok1 || !ok2 {
		t.Fatalf("命令框/文件页签缺失 send=%v file=%v", ok1, ok2)
	}
	if send.Y >= fileTab.Y {
		t.Errorf("命令框应在底部面板上方 send.Y=%v file.Y=%v", send.Y, fileTab.Y)
	}
	if send.X < 245 {
		t.Errorf("命令框不应横跨监控栏 send.X=%v", send.X)
	}
	// 页签条：无外层胶囊，页签高 27，整条 32。
	if fileTab.H < 27 || fileTab.H > 29 {
		t.Errorf("底部页签高度应为 27 左右，实际 %v", fileTab.H)
	}
	ttCmd.Close()
	a.tabs.Set(nil)
	a.activeTab.Set("")
	// 空连接列表：中间大号新增按钮；旧的底部行和双击提示不在了。
	empty := fakeApp(t)
	empty.cfg.Connections = nil
	empty.refreshConns()
	empty.recent.Set(nil)
	shot(t, "main-empty", empty.view, 1440, 900, "还没有连接", "＋ 新建连接", "连接管理", "设置")
	// 有终端标签：连接管理缩成图标按钮，文字按钮不在场。
	withTab := fakeApp(t)
	term, err := terminal.New(withTab.termOptions())
	if err != nil {
		t.Fatal(err)
	}
	withTab.tabs.Set([]*tab{{id: "t1", title: "hk", host: "192.0.2.10", term: term, exited: ui.NewSignal(false)}})
	withTab.activeTab.Set("t1")
	shot(t, "main-tab", withTab.view, 1440, 900, "hk", "历史", "文件", "传输", "命令")
	shotDark(t, "main-tab-dark", withTab.view, 1440, 900, true, "hk", "历史")
	// 浅色终端配色：命令区胶囊跟着配色变浅，不出现黑一块。
	{
		lightApp := fakeApp(t)
		lightApp.settings.TerminalScheme = "solarized-light"
		lt, err := terminal.New(lightApp.termOptions())
		if err != nil {
			t.Fatal(err)
		}
		lightApp.tabs.Set([]*tab{{id: "t1", title: "hk", host: "192.0.2.10", term: lt, exited: ui.NewSignal(false)}})
		lightApp.activeTab.Set("t1")
		shot(t, "main-tab-light-scheme", lightApp.view, 1440, 900, "hk", "历史")
	}
	// 终端滚动条不遮末列：喂满屏贴右缘长行，指针悬停终端显滚动条存图看。
	{
		tt := ui.NewTester(withTab.view, 1440, 900)
		tt.Frame()
		line := strings.Repeat("0123456789", 30) + "\r\n"
		term.Feed([]byte(strings.Repeat(line, 80)))
		time.Sleep(300 * time.Millisecond) // Feed 异步解析，等它落屏
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		tt.MoveTo(ui.Point{X: 900, Y: 300})
		tt.Frame()
		tt.Frame()
		saveTesterShot(t, "terminal-scrollbar", tt)
		tt.Close()
	}
	// 切换按钮三态：已连接可断开、已断开可重连、连接中禁用；
	// 标签名带状态后缀，圆点颜色靠截图人工确认。
	disc := withTab.tabs.Peek()[0]
	disc.connID = "c1"
	disc.ensureReconnectSignals()
	shot(t, "main-connected-toggle", withTab.view, 1440, 900, "断开连接")
	disc.exited.Set(true)
	disc.manualDisc.Set(true)
	withTab.fileReady.Set(false) // 断开后 showFiles 的结果：无 SFTP
	// 有页签断开也显示底栏，文件页出待命空状态；不显示断线横幅，
	// 重连入口是命令栏「重新连接」按钮，左上连接管理照常。
	shot(t, "main-disconnected", withTab.view, 1440, 900, "hk（已断开）", "重新连接",
		"文件", "传输", "命令", "未连接")
	{
		tt := ui.NewTester(withTab.view, 1440, 900)
		tt.Frame()
		mgr := 0
		for _, txt := range tt.Texts() {
			if txt == "已断开连接" || txt == "立即重连" {
				t.Errorf("已断开时不应有断线横幅文案 %q", txt)
			}
			if txt == "连接管理" {
				mgr++
			}
		}
		if mgr != 1 {
			t.Errorf("已断开时左上连接管理应只有一个，实际 %d 个", mgr)
		}
		tt.Close()
	}
	disc.manualDisc.Set(false)
	disc.autoAttempt.Set(2)
	shot(t, "main-disconnected-auto", withTab.view, 1440, 900, "hk（已断开）", "连接已断开，正在自动重连（第 2 次）", "立即重连", "重新连接")
	disc.autoAttempt.Set(0)
	disc.reconnecting.Set(true)
	shot(t, "main-disconnected-connecting", withTab.view, 1440, 900, "hk（连接中…）", "正在重新连接…", "连接中…", "文件", "传输", "命令")
	disc.reconnecting.Set(false)
	disc.exited.Set(false)
	withTab.fileReady.Set(true)
	ttTab := ui.NewTester(withTab.view, 1440, 900)
	ttTab.Frame()
	// 图标按钮的无障碍 Label 是「连接管理」，HasText 能查到它；
	// 画面上是文件夹图标不是文字按钮，靠 main-tab 截图人工确认。
	if r, ok := ttTab.Find("连接管理"); !ok || r.Y > 60 {
		t.Errorf("已连接时左上连接管理图标应在顶栏，rect=%v ok=%v", r, ok)
	}
	ttTab.Close()
	// 多标签溢出：14 个标签在 900×560 窄窗横向滚动，左右按钮固定，
	// 激活的最后一个滚入可见区。
	many := fakeApp(t)
	manyTabs := make([]*tab, 0, 14)
	for i := 1; i <= 14; i++ {
		manyTabs = append(manyTabs, &tab{
			id: "t" + strconv.Itoa(i), title: "server-" + strconv.Itoa(i),
			host: "192.0.2.10", term: term, exited: ui.NewSignal(false),
		})
	}
	many.tabs.Set(manyTabs)
	many.activeTab.Set("t14")
	left, bottom, tree := settings.DefaultLayout(900, 560)
	many.leftW.Set(left)
	many.sftpH.Set(bottom)
	many.treeW.Set(tree)
	shot(t, "main-many-tabs", many.view, 900, 560, "server-14", "向左滚标签")
	// 进程表头排序两态：默认内存带 ↓，切 CPU 后箭头跟过去且立即重排
	// （把 systemd 的 CPU 抬到最高，两种排序首行不同才看得出）。
	shot(t, "monitor-sort-mem", a.monitorPane, 244, 820, "内存 ↓", "CPU", "worker")
	procs := append([]monitor.Proc(nil), a.monData.Peek().procs...)
	procs[2].CPU = 9.9
	nv := *a.monData.Peek()
	nv.procs = procs
	a.monData.Set(&nv)
	a.setProcSort(true)
	if got := a.monData.Peek().procs[0].Name; got != "systemd" {
		t.Errorf("按 CPU 排序后首行 = %s, want systemd（9.9 最高）", got)
	}
	shot(t, "monitor-sort-cpu", a.monitorPane, 244, 820, "内存", "CPU ↓", "systemd")
	a.setProcSort(false)
	if got := a.monData.Peek().procs[0].Name; got != "worker" {
		t.Errorf("切回内存排序首行 = %s, want worker", got)
	}
	tt := ui.NewTester(a.view, 1440, 900)
	tt.Frame()
	if tt.HasText("双击直接连接") {
		t.Error("双击直接连接提示还在")
	}
	tt.Close()
	a.syncSettingSignals()
	shot(t, "settings", a.settingsWindowView, 660, 660, "外观", "终端", "连接", "监控", "文件", "命令", "关于", "主题", "默认布局", "恢复默认布局")
	shotDark(t, "settings-dark", a.settingsWindowView, 660, 660, true, "外观", "主题", "深色")
	shotDark(t, "main-dark", a.view, 1440, 900, true, "系统信息", "快速连接", "名称", "文件夹", "用户名")
	shotDark(t, "connwin-dark", a.connWindowView, 980, 640, true, "新建连接", "名称")
	shotDark(t, "keywin-dark", a.keyWindowView, 760, 480, true, "新建密钥", "还没有登记的密钥")
	shot(t, "keywin-empty", a.keyWindowView, 760, 480, "新建密钥", "还没有登记的密钥")
	// 密钥管理有数据：内缩圆角表头与行列对齐（截图人工核对）。
	a.cfg.Keys = []store.KeyEntry{{ID: "k1", Name: "主密钥", Path: "/home/user/.ssh/id_ed25519"}}
	a.keyVer.Set(a.keyVer.Peek() + 1)
	shot(t, "keywin", a.keyWindowView, 760, 480, "名称", "类型 / 指纹", "路径", "主密钥")
	a.cfg.Keys = nil
	a.keyVer.Set(a.keyVer.Peek() + 1)
	for page, want := range map[int][]string{
		1: {"字号", "字体", "光标样式", "滚动回溯", "选中自动复制", "右键粘贴", "配色方案", "默认深灰", "配色跟随外观", "F6 轮换焦点，Shift+F6 反向。"},
		2: {"连接超时", "保活间隔", "断线自动重连", "连接后关闭连接管理", "自动选中新标签"},
		3: {"刷新间隔", "进程表行数", "历史图点数"},
		4: {"跟随终端 cd", "显示隐藏文件", "下载默认目录", "传输完成提示", "并行传输数"},
		5: {"危险命令确认", "关闭窗口确认", "关闭标签确认"},
		6: {"版本", "检查更新", "打开配置目录", "开源许可", "查看许可"},
	} {
		a.setPage.Set(page)
		shot(t, "settings-"+setPages[page], a.settingsWindowView, 660, 660, want...)
	}
	// 终端页不再双写标签：开关文字就是标签，重复说明灰字不回来。
	a.setPage.Set(1)
	ttSet := ui.NewTester(a.settingsWindowView, 660, 660)
	ttSet.Frame()
	for _, gone := range []string{"松开鼠标就复制到剪贴板", "右键直接粘贴", "随外观浅/深切换",
		"留空用系统等宽字体。", "关掉一直用上面所选配色。", "焦点切换"} {
		if ttSet.HasText(gone) {
			t.Errorf("设置终端页不应再显示 %q", gone)
		}
	}
	ttSet.Close()
	a.setPage.Set(6)
	// 在线升级：假 Release 注入发现新版与下载中两态。
	a.upd.rel = &update.Release{Tag: "v0.3.0", Body: "示例更新说明：监控改版与传输表格。", Assets: []update.Asset{
		{Name: "liteshell-0.3.0-windows-amd64.zip"}, {Name: "liteshell-0.3.0-windows-amd64-setup.exe"},
		{Name: "liteshell-0.3.0-macos-universal.dmg"}, {Name: "liteshell-0.3.0-linux-amd64.tar.gz"},
	}}
	a.upd.status.Set("checking")
	a.upd.open.Set(true)
	shot(t, "update-checking", a.settingsWindowView, 760, 760, "检查更新", "正在检查更新…")
	a.upd.status.Set("available")
	shot(t, "update-available", a.settingsWindowView, 760, 760, "发现新版 v0.3.0", "示例更新说明")
	a.upd.status.Set("downloading")
	a.upd.detail.Set("liteshell-0.3.0-windows-amd64.zip")
	a.upd.progress.Set(0.42)
	shot(t, "update-downloading", a.settingsWindowView, 760, 760, "正在下载", "42%", "取消下载")
	a.upd.open.Set(false)
	a.upd.status.Set("idle")
	a.openLicenses()
	if a.licenseEditor == nil || !a.licenseEditor.ReadOnly ||
		!strings.Contains(a.licenseEditor.Buffer.String(), "MIT License") ||
		!strings.Contains(a.licenseEditor.Buffer.String(), "第三方许可") {
		t.Error("许可弹窗应只读展示内嵌全文")
	}
	shot(t, "licenses", a.settingsWindowView, 760, 760, "开源许可", "复制", "关闭")
	a.licenseOpen.Set(false)
	a.setPage.Set(0)
	// 连接中：工具栏转圈 + 名字，拨号期间不像没反应；底栏等标签建好一起出现。
	a.connecting.Set([]string{"hk"})
	shot(t, "main-connecting", a.view, 1280, 820, "正在连接 hk…", "快速连接")
	a.connecting.Set(nil)
	// 清空最近连接：直接清、无撤销，原地空状态且保持空。
	a.recent.Set(nil)
	a.recentOff.Set(true)
	shot(t, "quick-cleared", a.view, 1280, 820, "快速连接", "最近连接已清空", "＋ 新建连接", "连接管理")
	{
		tt := ui.NewTester(a.view, 1280, 820)
		tt.Frame()
		for _, txt := range tt.Texts() {
			if txt == "撤销" || txt == "已清空" {
				t.Error("清空最近连接不应再出撤销入口")
			}
		}
		tt.Close()
	}
	a.recent.Set([]string{"c1", "c3"})
	a.recentOff.Set(false)
	// 传输页签三态：空、进行中、失败。
	a.transferList.Set(nil)
	shot(t, "transfers-empty", a.transfersPane, 900, 420, "传输记录", "还没有传输记录")
	a.transferList.Set([]transfers.Record{{ID: 1, Dir: transfers.Download, Name: "backup.tar.gz", Local: "/tmp/backup.tar.gz", Remote: "/root/backup.tar.gz", Size: 1048576, Done: 524288, Status: transfers.Running, Started: time.Now()}})
	shot(t, "transfers-running", a.transfersPane, 900, 420, "下载 backup.tar.gz", "传输中 50%")
	a.transferList.Set([]transfers.Record{{ID: 2, Dir: transfers.Upload, Name: "config.yaml", Local: "/tmp/config.yaml", Remote: "/root/config.yaml", Size: 8192, Done: 1024, Status: transfers.Failed, Err: "permission denied", Started: time.Now()}})
	shot(t, "transfers-failed", a.transfersPane, 900, 420, "config.yaml", "失败")
	// 表格三态+排队：表头八列、大小 GB 量级完整、速度、状态色文案。
	a.transferList.Set([]transfers.Record{
		{ID: 3, Dir: transfers.Download, Name: "backup.tar.gz", Local: "/tmp/backup.tar.gz", Remote: "/root/backup.tar.gz", Size: 107374182400, Done: 53687091200, Status: transfers.Running, Speed: 5242880, Started: time.Now()},
		{ID: 4, Dir: transfers.Upload, Name: "app.zip", Local: "/tmp/app.zip", Remote: "/srv/app.zip", Size: 104857600, Done: 104857600, Status: transfers.Done, Speed: 10485760, Started: time.Now()},
		{ID: 5, Dir: transfers.Download, Name: "big.iso", Local: "/tmp/big.iso", Remote: "/root/big.iso", Size: 1073741824, Status: transfers.Queued, Started: time.Now()},
		{ID: 6, Dir: transfers.Download, Name: "movie.mkv", Local: "/tmp/movie.mkv", Remote: "/root/movie.mkv", Size: 2147483648, Done: 536870912, Status: transfers.Cancelled, Started: time.Now()},
	})
	shot(t, "transfers-table", a.transfersPane, 1100, 420, "文件名", "方向", "远程路径", "进度", "大小", "速度", "状态", "时间", "50.0G / 100.0G", "5.0M/s", "已完成", "10.0M/s", "排队中", "已取消", "操作")
	{
		// 大小列定宽不截断：最宽文本量测 136，列宽须盖住；窄窗缩路径不缩大小。
		tt := ui.NewTester(a.transfersPane, 700, 420)
		tt.Frame()
		tt.Frame()
		if r, ok := tt.Find("50.0G / 100.0G"); !ok || r.W < 136 {
			t.Errorf("窄窗大小列应完整显示，实测 ok=%v W=%v", ok, r.W)
		}
		if r, ok := tt.Find("backup.tar.gz"); !ok || r.W < 130 {
			t.Errorf("窄窗文件名列应保底宽，实测 ok=%v W=%v", ok, r.W)
		}
		for _, hidden := range []string{"远程路径", "速度", "时间"} {
			if _, ok := tt.Find(hidden); ok {
				t.Errorf("窄窗应隐藏%s列", hidden)
			}
		}
		saveTesterShot(t, "transfers-narrow", tt)
		tt.Close()
	}
	// 页签角标：只计传输中+排队+失败（此组 2 条），已完成/已取消不计。
	a.transferBadge.Set(transferBadgeCount(a.transferList.Peek()))
	a.bottomTab.Set(bottomTransfers)
	shot(t, "transfers-badge", a.bottomPane, 1100, 420, "传输", "2", "传输记录")
	a.bottomTab.Set(bottomFiles)
	a.transferBadge.Set(0)
	a.transferList.Set(nil)
	// 命令页两态：「全部」右侧保留分组标题，选单个分类不重复标题；
	// 右上角不显示总数（左侧「全部」已带数量）。Texts 含行 Label，故计数多 1。
	a.cmdGroupsSig.Set([]commands.Group{
		{Name: "常用", Commands: []commands.Command{{Name: "清屏", Command: "clear"}, {Name: "磁盘", Command: "df -h"}}},
		{Name: "系统", Commands: []commands.Command{{Name: "内存", Command: "free -m"}, {Name: "端口", Command: "ss -tlnp"}}},
	})
	countText := func(tt *ui.Tester, want string) int {
		n := 0
		for _, s := range tt.Texts() {
			if s == want {
				n++
			}
		}
		return n
	}
	a.cmdSelGroup.Set("")
	shot(t, "commands-all", a.commandsPane, 900, 420, "全部", "常用", "系统", "清屏", "内存", "连接后可用，右键可编辑")
	ttCmdAll := ui.NewTester(a.commandsPane, 900, 420)
	ttCmdAll.Frame()
	if countText(ttCmdAll, "常用") != 3 || countText(ttCmdAll, "共 4 条") != 0 {
		t.Errorf("全部视图应保留分组标题且无右侧总数，texts=%v", ttCmdAll.Texts())
	}
	ttCmdAll.Close()
	a.cmdSelGroup.Set("常用")
	shot(t, "commands-single", a.commandsPane, 900, 420, "全部", "常用", "清屏", "磁盘")
	ttCmdSingle := ui.NewTester(a.commandsPane, 900, 420)
	ttCmdSingle.Frame()
	if countText(ttCmdSingle, "常用") != 2 || countText(ttCmdSingle, "共 4 条") != 0 {
		t.Errorf("单分类视图不应重复分组标题或显示右侧总数，texts=%v", ttCmdSingle.Texts())
	}
	ttCmdSingle.Close()
	a.cmdSelGroup.Set("")
	a.cmdGroupsSig.Set(nil)
	// 已删除连接行：次要色 + 后缀区分。
	a.cfg.Connections = append(a.cfg.Connections, store.Connection{ID: "c9", Name: "old", Host: "192.0.2.40", Port: 22, User: "root", Auth: "password", Deleted: true})
	a.refreshConns()
	a.connShowDeleted.Set(true)
	shot(t, "connwin-deleted", a.connWindowView, 980, 640, "old（已删除）", "显示已删除")
	a.connShowDeleted.Set(false)
	a.cfg.Connections = a.cfg.Connections[:len(a.cfg.Connections)-1]
	a.refreshConns()
	// 命令/分类/密钥弹窗：标题栏关闭钮、底部分割线右对齐按钮。
	a.cmdGroupsSig.Set([]commands.Group{{Name: "常用"}})
	a.cmdEditName = ""
	a.cmdFormOpen.Set(true)
	shot(t, "cmd-dialog", a.view, 900, 700, "新建命令", "关闭", "名称", "命令", "分类", "取消", "保存")
	a.cmdFormOpen.Set(false)
	a.groupEditOld = ""
	a.groupFormOpen.Set(true)
	shot(t, "group-dialog", a.view, 900, 700, "新建分类", "关闭", "分类名", "取消", "保存")
	a.groupFormOpen.Set(false)
	a.cmdGroupsSig.Set(nil)
	a.keyFormOpen.Set(true)
	shot(t, "key-dialog", a.keyWindowView, 760, 480, "新建密钥", "关闭", "名称", "私钥文件", "口令", "取消", "登记")
	a.keyFormOpen.Set(false)
	// 系统信息弹窗：硬盘只剩物理盘一行（dm-* 已在解析层过滤）。
	info, err := monitor.ParseSysInfo("===HOST===\nalpine-host\n" +
		"===OS===\nPRETTY_NAME=\"Alpine Linux v3.25\"\n===KERNEL===\n6.6.0-generic\n" +
		"===ARCH===\nx86_64\n===CPU===\nmodel name\t: Example CPU @ 2.00GHz\n4\n" +
		"===MEM===\nMemTotal:        8388608 kB\n===UPTIME===\n172800.00 600000.00\n" +
		"===IP===\n2: eth0    inet 192.0.2.170/24 scope global eth0\n" +
		"===DISK===\nSYS dm-0 16777216\nSYS dm-1 142163968\n" +
		"SYS nvme0n1 488397168 EXAMPLE NVMe 250GB\n")
	if err != nil {
		t.Fatal(err)
	}
	a.sysInfoData.Set(&info)
	a.sysInfoOpen.Set(true)
	shot(t, "sysinfo", a.view, 900, 700, "系统信息", "2 天", "硬盘", "nvme0n1  232.9 GB  EXAMPLE NVMe 250GB")
	a.sysInfoOpen.Set(false)
	// 修改权限弹窗：简洁版三组勾选，文件夹默认递归，无八进制/特殊位/递归勾选。
	a.openChmodIn(a.active(), files.Entry{Name: "app", IsDir: true, Mode: 0o755 | os.ModeDir}, "/root")
	a.chmodCount.Set(12)
	shot(t, "chmod", a.view, 900, 700, "修改文件权限", "app", "所有者", "组", "其他", "读取", "写入", "执行", "应用权限", "取消")
	a.chmodOpen.Set(false)
	// 主机密钥弹窗：指纹完整显示不截断，苹果风格自定义弹窗。
	fp := "SHA256:vmj5rxibyv9ui485dp5bN83ymoP3VgPgWj0123456789abcd"
	a.alertsMain.current = &alertReq{kind: alertHostKey, title: "首次连接",
		body: "192.0.2.10:22", fp: fp,
		detail:  "和服务器上核对一致再信任，确认后保存，以后变了会先停下来让你确认是否更新。",
		buttons: []alertButton{{label: "取消"}, {label: "信任并连接", primary: true}}}
	a.alertsMain.open.Set(true)
	shot(t, "hostkey", a.view, 900, 700, "首次连接", "192.0.2.10:22", "主机密钥指纹", fp, "复制", "取消", "信任并连接")
	a.alertsMain.open.Set(false)
	a.alertsMain.current = &alertReq{kind: alertMismatch, title: "主机密钥变了",
		body: "192.0.2.10:22 的指纹和保存的对不上。", fp: fp,
		oldFP:   "SHA256:oldoldoldoldoldoldoldoldoldoldoldoldold00",
		detail:  "确认服务器确实重装、换机或 IP 已给新机器后，更新为现在的指纹并继续连接。不是你改的就取消连接。",
		buttons: []alertButton{{label: "取消连接"}, {label: "更新指纹并连接", danger: true}}}
	a.alertsMain.open.Set(true)
	shot(t, "hostkey-mismatch", a.view, 900, 700, "主机密钥变了", "保存的指纹", "现在的指纹", fp, "取消连接", "更新指纹并连接")
	a.alertsMain.open.Set(false)
	// 错误弹窗：人话正文 + 原始错误块 + 复制。
	a.alertsMain.current = &alertReq{kind: alertError, title: "连不上 192.0.2.10:22",
		body:    "操作没完成，可以重试一次；还不行，复制下面的原始错误排查。",
		detail:  "dial tcp 192.0.2.10:22: connect: connection refused",
		buttons: []alertButton{{label: "知道了", primary: true}}}
	a.alertsMain.open.Set(true)
	shot(t, "error-dialog", a.view, 900, 700, "连不上 192.0.2.10:22", "原始错误", "复制", "知道了",
		"dial tcp 192.0.2.10:22: connect: connection refused")
	a.alertsMain.open.Set(false)
	a.alertsMain.current = nil
	// 编辑器 VS Code 样式：标签条/面包屑/状态栏，浅深、未保存、查找三态。
	fakeEditor := func(modified, find bool) *editorWin {
		content := "# 示例配置\nserver:\n  host: 192.0.2.10\n  port: 8443\n  # 注释一行\nlog:\n  level: info\n  file: /var/log/app.log\n"
		buf := editor.NewBuffer(content)
		lang := languageFor("config.yaml")
		buf.SetLanguage(lang)
		st := &editor.State{Buffer: buf, LineNumbers: editor.LineNumbersOn, KeepScrollbars: true,
			Font: editor.Font{Size: textBody}, LineHeight: 1.5, BracketColors: true,
			Theme: vscodeEditorTheme(), RenderFindBar: vscodeFindBar}
		ed := &editorWin{alerts: newAlertCenter(), app: a, name: "config.yaml",
			remote: "/etc/app/config.yaml", ending: "LF", buf: buf, st: st, lang: lang,
			status: ui.NewSignal("已打开"), closed: &atomic.Bool{}}
		if modified {
			buf.Edit(editor.Edit{Start: 0, End: 0, Text: "# 改了一行\n"})
		}
		if find {
			st.Find("server")
		}
		return ed
	}
	shot(t, "editor", fakeEditor(false, false).view, 900, 640,
		"config.yaml", "etc", "app", "保存", "行 1，列 1", "UTF-8", "LF")
	shotDark(t, "editor-dark", fakeEditor(false, false).view, 900, 640, true,
		"config.yaml", "etc", "保存", "UTF-8")
	shot(t, "editor-unsaved", fakeEditor(true, false).view, 900, 640,
		"config.yaml", "未保存", "保存")
	shot(t, "editor-find", fakeEditor(false, true).view, 900, 640,
		"config.yaml", "查找", "区分大小写", "关闭查找")
	// JSON 编辑器右键菜单：原有项保留，末尾加「格式化文档」；点它排版
	// 且标未保存。非 JSON 不出这一项。
	{
		buf := editor.NewBuffer("{\"z\":1,\"a\":{\"b\":[2,3]}}\n")
		lang := languageFor("config.json")
		buf.SetLanguage(lang)
		st := &editor.State{Buffer: buf, LineNumbers: editor.LineNumbersOn, KeepScrollbars: true,
			Font: editor.Font{Size: textBody}, LineHeight: 1.5, BracketColors: true,
			Theme: vscodeEditorTheme(), RenderFindBar: vscodeFindBar}
		ed := &editorWin{alerts: newAlertCenter(), app: a, name: "config.json",
			remote: "/etc/app/config.json", ending: "LF", buf: buf, st: st, lang: lang,
			status: ui.NewSignal("已打开"), closed: &atomic.Bool{}}
		st.ContextMenu = ed.contextMenu
		tt := ui.NewTester(ed.view, 900, 640)
		tt.Frame()
		tt.RightClickAt(ui.Point{X: 300, Y: 200})
		tt.Frame()
		menuHas(t, tt, "Copy", "Paste", "格式化文档")
		saveTesterShot(t, "editor-json-menu", tt)
		if err := tt.ChooseMenuItem("格式化文档"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !buf.Modified() {
			t.Error("格式化后应标未保存")
		}
		if got := buf.String(); !strings.HasPrefix(got, "{\n  \"z\": 1,") {
			t.Errorf("格式化结果不对: %q", got)
		}
		tt.Close()
	}
}

// TestMonitorDiskFillsHeight 磁盘表撑满剩余高度：高窗 16 行全在视口内；
// 矮窗上面内容完整，滚动后能看到磁盘末行。
func TestMonitorDiskFillsHeight(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	tt := ui.NewTester(a.monitorPane, 220, 1200)
	defer tt.Close()
	tt.Frame()
	r, ok := tt.Find("/snap/core")
	if !ok || r.Y+r.H > 1200 {
		t.Fatalf("高窗末行不在视口内: %+v ok=%v", r, ok)
	}
	ts := ui.NewTester(a.monitorPane, 220, 560)
	defer ts.Close()
	ts.Frame()
	if _, ok := ts.Find("系统信息"); !ok {
		t.Fatal("矮窗上面内容被挤没")
	}
	for i := 0; i < 10; i++ {
		ts.Scroll(ui.Point{X: 150, Y: 300}, 0, 600)
		ts.Frame()
	}
	r, ok = ts.Find("/snap/core")
	if !ok || r.Y < 0 || r.Y+r.H > 560 {
		t.Fatalf("矮窗滚动后末行不可见: %+v ok=%v", r, ok)
	}
}

// TestFilesToolbarOneRow 搜索展开时宽/中/窄三档工具栏保持一排：
// 地址框通栏顶最左（横跨目录树上方）、搜索框在其右、跟随 cd 与
// 上一级同行且不超出右缘；工具栏无后退/新建等已精简图标；无状态栏计数。
func TestFilesToolbarOneRow(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	a.fileSearch.Set(true)
	for _, w := range []float32{1400, 1100, 900} {
		tt := ui.NewTester(a.filesPane, w, 420)
		tt.Frame()
		back, ok1 := tt.Find("上一级")
		follow, ok2 := tt.Find("跟随终端目录")
		// 地址框是输入框、值不在文案里；用搜索框关闭钮位置验顺序：
		// 关闭钮在搜索框右端，应在上一级图标左侧，且与其同行。
		closeBtn, ok3 := tt.Find("关闭搜索")
		if !ok1 || !ok2 || !ok3 {
			t.Fatalf("宽 %v: 工具栏元素缺失 back=%v follow=%v close=%v", w, ok1, ok2, ok3)
		}
		if closeBtn.X >= back.X {
			t.Errorf("宽 %v: 顺序应为地址→搜索→图标 close.X=%v up.X=%v", w, closeBtn.X, back.X)
		}
		if follow.Y-back.Y > 14 || back.Y-follow.Y > 14 { // 同行内基线差几像素
			t.Errorf("宽 %v: 工具栏折行了 back.Y=%v follow.Y=%v", w, back.Y, follow.Y)
		}
		if follow.X+follow.W > w {
			t.Errorf("宽 %v: 跟随 cd 被裁 right=%v", w, follow.X+follow.W)
		}
		for _, gone := range []string{"后退", "前进", "新建文件", "新建文件夹", "重命名", "删除", "复制当前目录路径", "上传文件夹"} {
			if tt.HasText(gone) {
				t.Errorf("宽 %v: 工具栏还留着已精简的 %q", w, gone)
			}
		}
		// 地址框通栏：左缘在目录树上方（树宽至少 110，地址框 X 应远小于它），
		// 且工具栏在目录树/文件表上方。
		if addr, ok := tt.Find("/root"); ok && addr.X > 40 {
			t.Errorf("宽 %v: 地址框没通栏顶左 addr.X=%v", w, addr.X)
		}
		if tt.HasText("共 6 项") {
			t.Errorf("宽 %v: 状态栏计数还在", w)
		}
		tt.Close()
	}
}

// TestFileTableCompact 文件表右松密度：表头 30（局部主题 Spacing 3.75）、
// 行高 30（14px 字）；窄宽大小/修改时间列仍在画面内。
func TestFileTableCompact(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	tt := ui.NewTester(a.filesPane, 900, 420)
	defer tt.Close()
	tt.Frame()
	tt.Frame() // 第二帧文件名列按面板宽定宽
	head, ok1 := tt.Find("文件名")
	r0, ok2 := tt.Find("app")
	r1, ok3 := tt.Find("backup.tar.gz") // 目录在前、其余按名排，这是第二行
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("文件表元素缺失 head=%v r0=%v r1=%v texts=%v", ok1, ok2, ok3, tt.Texts())
	}
	if d := r1.Y - r0.Y; d != fileRowH {
		t.Errorf("文件行距应 %v，实测 %v（r0=%+v r1=%+v）", fileRowH, d, r0, r1)
	}
	// 表头文字居中于 30 高表头、首行文字居中于 30 高行：中心距约 30。
	if d := (r0.Y + r0.H/2) - (head.Y + head.H/2); d > fileRowH+1 {
		t.Errorf("表头应为 30，表头到首行中心距 %v（head=%+v r0=%+v）", d, head, r0)
	}
	// 900 宽文件面板全列可见：用户组表头不省略、右缘不超出画面。
	if owner, ok := tt.Find("用户组"); !ok || owner.X+owner.W > 900 {
		t.Errorf("900 宽用户组列应全露: %+v ok=%v", owner, ok)
	}
}

// TestBottomTabBarAboveContent 页签条在内容区上方；收起只剩页签条贴底无空白。
func TestBottomTabBarAboveContent(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	a.tabs.Set([]*tab{{id: "t1", title: "server-1", host: "192.0.2.10", exited: ui.NewSignal(false)}})
	a.bottomHidden.Set(false)
	_, h, _ := a.defaultLayout()
	a.sftpH.Set(h)
	tt := ui.NewTester(a.view, 1440, 900)
	tt.Frame()
	tt.Frame()
	tab, okTab := tt.Find("文件")
	head, okHead := tt.Find("文件名")
	if !okTab || !okHead || tab.Y >= head.Y {
		t.Errorf("页签条应在内容区上方: tab=%+v head=%+v", tab, head)
	}
	tt.Close()
	// 同一窗口里收起：高度真释放到 37，页签条在底边无空白带；展开恢复。
	a.bottomHidden.Set(false)
	a.sftpH.Set(h)
	tt = ui.NewTester(a.view, 1440, 900)
	defer tt.Close()
	tt.Frame()
	// toggleBottom 本体要写 settings/切主题，无头测不了；这里照它的状态变化走。
	a.bottomHPrev = a.sftpH.Peek()
	a.bottomHidden.Set(true)
	a.sftpH.Set(bottomBarH)
	tt.Frame()
	tt.Frame()
	if a.sftpH.Peek() != bottomBarH {
		t.Errorf("收起后底栏高应 37，实测 %v", a.sftpH.Peek())
	}
	if tab, ok := tt.Find("文件"); !ok || tab.Y < 860 || tab.Y+tab.H > 900 {
		t.Errorf("收起后页签条应在底边无空白: %+v ok=%v", tab, ok)
	}
	a.bottomHidden.Set(false)
	a.sftpH.Set(a.bottomHPrev)
	tt.Frame()
	if a.sftpH.Peek() != h {
		t.Errorf("展开应恢复原高 %v，实测 %v", h, a.sftpH.Peek())
	}
}

// TestFileBlankMenu 空白处右键出未选中态菜单（作用于选中项的操作置灰，
// 刷新/后退前进/复制当前目录路径/上传/打包传输/新建可用），行上右键是选中态。
func TestFileBlankMenu(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	tt := ui.NewTester(a.filesPane, 900, 420)
	defer tt.Close()
	tt.Frame()
	tt.RightClickAt(ui.Point{X: 450, Y: 380}) // 列表下方空白
	tt.Frame()
	menu := tt.Menu()
	for _, want := range []string{"刷新", "后退", "前进", "打开", "编辑", "复制", "粘贴", "复制当前目录路径", "下载", "上传文件…", "上传文件夹…", "打包传输", "新建文件", "新建文件夹", "重命名", "删除", "快速删除（rm 命令）", "修改权限"} {
		found := false
		for _, item := range menu {
			if item == want {
				found = true
			}
		}
		if !found {
			t.Errorf("空白菜单缺 %q，现有 %v", want, menu)
		}
	}
}

// TestMonitorTableHeadAlign 表头与列对齐：磁盘「已用/总量」右对齐压数字列、
// 「挂载路径」左对齐；进程表头三列与表体同 x。
func TestMonitorTableHeadAlign(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	tt := ui.NewTester(a.monitorPane, 180, 820)
	defer tt.Close()
	tt.Frame()
	path, ok1 := tt.Find("挂载路径")
	avail, ok2 := tt.Find("已用/总量")
	size, ok3 := tt.Find("2.5G/4.9G")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("磁盘表元素缺失 path=%v avail=%v size=%v texts=%v", ok1, ok2, ok3, tt.Texts())
	}
	if path.X > 20 {
		t.Errorf("路径应左对齐 x=%v", path.X)
	}
	if d := (avail.X + avail.W) - (size.X + size.W); d > 2 || d < -2 {
		t.Errorf("已用/总量右缘应压数字列右缘 head=%+v size=%+v", avail, size)
	}
	// 进程表头「进程」与表体进程名同 x（内存/CPU 与占用条标签同名，不查）。
	cmd, ok3 := tt.Find("进程")
	proc, ok4 := tt.Find("worker")
	if !ok3 || !ok4 {
		t.Fatalf("进程表元素缺失 cmd=%v proc=%v", ok3, ok4)
	}
	if cmd.X != proc.X {
		t.Errorf("进程表头应与表体同 x head=%v body=%v", cmd.X, proc.X)
	}
	// 占用条数值成列：三行百分比右缘一致，已用/总量右缘一致。
	pcts := []string{"23%", "41%", "0%"}
	var pctRight float32
	for i, s := range pcts {
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("占用条百分比缺失 %s", s)
		}
		if i == 0 {
			pctRight = r.X + r.W
		} else if d := (r.X + r.W) - pctRight; d > 1 || d < -1 {
			t.Errorf("百分比 %s 右缘 %v，应与首行 %v 对齐", s, r.X+r.W, pctRight)
		}
	}
	details := []string{"193M/470M", "0/0"}
	var detRight float32
	for i, s := range details {
		r, ok := tt.Find(s)
		if !ok {
			t.Fatalf("占用条已用/总量缺失 %s", s)
		}
		if i == 0 {
			detRight = r.X + r.W
		} else if d := (r.X + r.W) - detRight; d > 1 || d < -1 {
			t.Errorf("已用/总量 %s 右缘 %v，应与首行 %v 对齐", s, r.X+r.W, detRight)
		}
	}
}

// TestFileTableFillsHeight 文件行填满到最底边（像目录树那样最后一行
// 半截露着）：多条目时末行下空白不超过 6，底边 10px 条带里有行内容
// （文字/图标/行分隔线）而不是纯背景；底栏拖高后两帧内同样填满。
// 目录树同查（树行不提前截断）。
func TestFileTableFillsHeight(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	dense := make([]files.Entry, 0, 40)
	for i := 1; i <= 40; i++ {
		dense = append(dense, files.Entry{
			Name: "file-" + strconv.Itoa(i) + ".txt", Size: int64(i * 1024),
			ModTime: time.Now(), Mode: 0o644,
		})
	}
	a.fileList.Set(dense)
	// 目录树塞 40 个子目录，行填满与否一起量。
	ft := &tab{id: "tf", title: "hk", host: "192.0.2.10",
		files:   &files.Client{},
		fileDir: "/", fileHome: "/root", exited: ui.NewSignal(false),
		tree: dirtree.New(true)}
	ft.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	dirs := make([]string, 0, 40)
	for i := 1; i <= 40; i++ {
		dirs = append(dirs, "dir-"+strconv.Itoa(i))
	}
	ft.tree.SetChildren("/", dirs)
	ft.tree.EnsureAncestors("/dir-1")

	a.tabs.Set([]*tab{ft}) // 挂标签让底栏显示，整窗量文件行填满
	check := func(tt *ui.Tester, label string, winH float32, withTree bool) {
		t.Helper()
		head, ok := tt.Find("文件名")
		if !ok {
			t.Fatalf("%s: 表头缺失", label)
		}
		contentBottom := winH // sftpPane 底部不留内边距，行填满到最底边
		want := int((contentBottom - (head.Y + head.H)) / fileRowH)
		vis := 0
		lastBottom := float32(0)
		for i := 1; i <= 40; i++ {
			if r, ok := tt.Find("file-" + strconv.Itoa(i) + ".txt"); ok && r.Y < contentBottom {
				vis++
				if r.Y+fileRowH > lastBottom {
					lastBottom = r.Y + fileRowH
				}
			}
		}
		if vis < want-1 {
			t.Errorf("%s: 可见行 %d，应约 %d（表头底 %.0f 内容底 %.0f）",
				label, vis, want, head.Y+head.H, contentBottom)
		}
		if blank := contentBottom - lastBottom; blank > 6 {
			t.Errorf("%s: 末行下空白 %.0f，超过 6", label, blank)
		}
		// 底边 10px 条带像素查：Find 能找到视口外预挂的行，量位置
		// 查不出底部内边距留的空白带，像素能。10 小于旧底部内边距
		// 12 能抓回归；行高 28 时部分行文字可能不进最底 6px。
		// （非背景像素），纯背景说明行没填到最底边。
		img := tt.Image()
		nonBg := 0
		for y := img.Bounds().Dy() - 10; y < img.Bounds().Dy(); y++ {
			for x := int(head.X); x < img.Bounds().Dx() && x < int(head.X)+500; x++ {
				if c := img.RGBAAt(x, y); c.R < 245 || c.G < 245 || c.B < 245 {
					nonBg++
				}
			}
		}
		if nonBg == 0 {
			t.Errorf("%s: 底边 10px 条带纯背景，文件行没填满到最底边", label)
		}
		if !withTree {
			return
		}
		// 目录树：可见树行同样贴到内容底附近（树区下内边距 2，左紧行高 22）。
		treeVis := 0
		treeBottom := float32(0)
		for i := 1; i <= 40; i++ {
			if r, ok := tt.Find("dir-" + strconv.Itoa(i)); ok && r.Y < winH {
				treeVis++
				if r.Y+treeRowH > treeBottom {
					treeBottom = r.Y + treeRowH
				}
			}
		}
		if treeVis == 0 || winH-treeBottom > 6 {
			t.Errorf("%s: 目录树可见行 %d，末行底 %.0f，距窗底 %.0f",
				label, treeVis, treeBottom, winH-treeBottom)
		}
	}

	for _, sz := range [][2]int{{1440, 900}, {1280, 820}, {900, 600}} {
		left, bottom, tree := settings.DefaultLayout(sz[0], sz[1])
		a.leftW.Set(left)
		a.sftpH.Set(bottom)
		a.treeW.Set(tree)
		tt := ui.NewTester(a.view, float32(sz[0]), float32(sz[1]))
		tt.Frame()
		tt.Frame()
		check(tt, "main-"+strconv.Itoa(sz[0])+"x"+strconv.Itoa(sz[1]), float32(sz[1]), false)
		tt.Close()
	}
	// 底栏拖高：高度信号变化后两帧内行按新高度填满（真机靠
	// invalidateMain 补帧，这里手动跑两帧等价验证）。
	left, _, tree := settings.DefaultLayout(1440, 900)
	a.leftW.Set(left)
	a.treeW.Set(tree)
	a.sftpH.Set(279)
	tt := ui.NewTester(a.view, 1440, 900)
	tt.Frame()
	tt.Frame()
	a.sftpH.Set(500)
	tt.Frame()
	tt.Frame()
	check(tt, "bottom-drag-500", 900, false)
	a.sftpH.Set(200)
	tt.Frame()
	tt.Frame()
	check(tt, "bottom-drag-200", 900, false)
	tt.Close()
	// 目录树在 filesPane 里单独量（主视图活动标签要终端，假标签没有）。
	a.tabs.Set([]*tab{ft})
	a.activeTab.Set("tf")
	for _, h := range []float32{420, 317, 300} {
		tp := ui.NewTester(a.filesPane, 1400, h)
		tp.Frame()
		tp.Frame()
		check(tp, "filesPane-1400x"+strconv.Itoa(int(h)), h, true)
		tp.Close()
	}
}

// TestLayoutStableAcrossMinimize 最小化恢复布局不变：过渡小宽不钳
// 分区，resize 序列前后列宽与分区尺寸一致，文件名列封顶 420。
func TestLayoutStableAcrossMinimize(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	a.leftW.Set(244)
	a.treeW.Set(200)
	a.sftpH.Set(279)
	// 最小化过渡宽（160/0/600）不许改分区。
	for _, w := range []int{0, 160, 600, 899} {
		a.clampLayoutFor(w)
		if a.leftW.Peek() != 244 || a.treeW.Peek() != 200 {
			t.Fatalf("过渡宽 %d 不应改分区，实测 left=%v tree=%v", w, a.leftW.Peek(), a.treeW.Peek())
		}
	}
	// 正常宽窗不钳、900 窄窗仍钳到组合约束内。
	a.clampLayoutFor(1440)
	if a.leftW.Peek() != 244 || a.treeW.Peek() != 200 {
		t.Fatalf("1440 不应改分区，实测 left=%v tree=%v", a.leftW.Peek(), a.treeW.Peek())
	}
	a.clampLayoutFor(900)
	if a.leftW.Peek()+a.treeW.Peek() > 900-504 {
		t.Fatalf("900 应钳到 %v 内，实测 %v+%v", 900-504, a.leftW.Peek(), a.treeW.Peek())
	}
	// 列宽：宽窗启动与 resize 后文件名列都封顶 420 不漂移。
	a.leftW.Set(244)
	a.treeW.Set(200)
	tt := ui.NewTester(a.filesPane, 1400, 420)
	tt.Frame()
	tt.Frame()
	name, ok1 := tt.Find("文件名")
	size, ok2 := tt.Find("大小")
	if !ok1 || !ok2 {
		t.Fatalf("文件表元素缺失 name=%v size=%v", ok1, ok2)
	}
	if size.X-name.X > 420+24 {
		t.Errorf("宽窗文件名列应封顶约 420，大小列 x 偏移 %v", size.X-name.X)
	}
	off := size.X - name.X
	tt.Resize(900, 420)
	tt.Frame()
	tt.Frame()
	tt.Resize(1400, 420)
	tt.Frame()
	tt.Frame()
	name2, _ := tt.Find("文件名")
	size2, _ := tt.Find("大小")
	if size2.X-name2.X != off {
		t.Errorf("resize 往返后文件名列宽应不变，改前偏移 %v 改后 %v", off, size2.X-name2.X)
	}
	tt.Close()
}

// thumbPixels 数右缘 24px 内滑块色像素：滑块叠浅色底实测
// (167,168,174)~(174,174,179)，与底色 (238+) 拉开。
func thumbPixels(tt *ui.Tester) int {
	img := tt.Image()
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Max.X - 24; x < b.Max.X; x++ { // 让位后滑块不在最右缘，窗口放宽
			c := img.RGBAAt(x, y)
			if c.R >= 158 && c.R <= 184 && c.G >= c.R && c.G-c.R <= 3 && c.B-c.R >= 3 && c.B-c.R <= 9 {
				n++
			}
		}
	}
	return n
}

// TestScrollbarOverflowOnly 滚动条规则：内容溢出才出现且常显
// （指针不在上面也画），不满一屏不画；有条时内容收拢让位、
// 没条时贴边不留空。监控磁盘表与文件表各一例。
func TestScrollbarOverflowOnly(t *testing.T) {
	skipUIShot(t)
	a := fakeApp(t)
	// 监控 560 高：磁盘表溢出，滑块常显，内容收拢。
	tt := ui.NewTester(a.monitorPane, 220, 560)
	tt.Frame()
	tt.Frame()
	if n := thumbPixels(tt); n < 200 {
		t.Errorf("监控溢出时右缘应有常显滑块，滑块像素仅 %d", n)
	}
	overflowBtn, ok := tt.Find("系统信息详情")
	if !ok {
		t.Fatal("监控溢出时找不到详情按钮")
	}
	saveTesterShot(t, "scrollbar-monitor-overflow", tt)
	tt.Close()
	// 监控 1500 高：内容不满，右缘无滑块，内容贴边。
	tt = ui.NewTester(a.monitorPane, 220, 1500)
	tt.Frame()
	tt.Frame()
	if n := thumbPixels(tt); n > 260 {
		t.Errorf("监控不满一屏时不应画滑块，滑块像素 %d", n)
	}
	fitBtn, ok := tt.Find("系统信息详情")
	if !ok {
		t.Fatal("监控不满时找不到详情按钮")
	}
	if d := (fitBtn.X + fitBtn.W) - (overflowBtn.X + overflowBtn.W); d < scrollGutter-1 || d > scrollGutter+1 {
		t.Errorf("没滚动条时内容应比有条时宽 %v，实测差 %v", scrollGutter, d)
	}
	saveTesterShot(t, "scrollbar-monitor-fit", tt)
	tt.Close()
	// 文件表 40 项 420 高：溢出常显；6 项 800 高：不画。
	dense := make([]files.Entry, 0, 40)
	for i := 1; i <= 40; i++ {
		dense = append(dense, files.Entry{Name: "file-" + strconv.Itoa(i) + ".txt",
			Size: int64(i * 1024), ModTime: time.Now(), Mode: 0o644})
	}
	saved := a.fileList.Peek()
	a.fileList.Set(dense)
	tt = ui.NewTester(a.filesPane, 900, 420)
	tt.Frame()
	tt.Frame()
	if n := thumbPixels(tt); n < 200 {
		t.Errorf("文件表溢出时右缘应有常显滑块，滑块像素仅 %d", n)
	}
	saveTesterShot(t, "scrollbar-files-overflow", tt)
	tt.Close()
	a.fileList.Set(saved)
	tt = ui.NewTester(a.filesPane, 900, 800)
	tt.Frame()
	tt.Frame()
	if n := thumbPixels(tt); n > 260 {
		t.Errorf("文件表不满一屏时不应画滑块，滑块像素 %d", n)
	}
	saveTesterShot(t, "scrollbar-files-fit", tt)
	tt.Close()
}

// 传输角标只计需要关注的：传输中+排队+失败。
func TestTransferBadgeCount(t *testing.T) {
	records := []transfers.Record{
		{Status: transfers.Running}, {Status: transfers.Queued},
		{Status: transfers.Failed}, {Status: transfers.Done},
		{Status: transfers.Cancelled},
	}
	if n := transferBadgeCount(records); n != 3 {
		t.Errorf("角标应为 3，实得 %d", n)
	}
	if n := transferBadgeCount(nil); n != 0 {
		t.Errorf("无记录角标应为 0，实得 %d", n)
	}
}

// 传输表窄宽按远程路径→速度→时间顺序隐藏，保文件名 140。
func TestTransferColsForWidth(t *testing.T) {
	if c := transferColsForWidth(1100); !c.remote || !c.speed || !c.time {
		t.Errorf("宽窗应全列，实得 %+v", c)
	}
	if c := transferColsForWidth(900); c.remote || !c.speed || !c.time {
		t.Errorf("900 应只藏远程路径，实得 %+v", c)
	}
	if c := transferColsForWidth(800); c.remote || c.speed || !c.time {
		t.Errorf("800 应藏远程路径与速度，实得 %+v", c)
	}
	if c := transferColsForWidth(700); c.remote || c.speed || c.time {
		t.Errorf("700 应藏远程路径/速度/时间，实得 %+v", c)
	}
}

// 占用条定版三色：CPU 蓝、内存绿、交换橙，≥90 变红；磁盘条按等级绿/橙/红。
func TestBarColorGrades(t *testing.T) {
	if cBarCPU == cBarMem || cBarMem == cBarSwap || cBarCPU == cBarSwap {
		t.Error("CPU/内存/交换三条应各用一色，不能同色")
	}
	if barColor(cBarCPU, 41) != cBarCPU || barColor(cBarCPU, 89) != cBarCPU {
		t.Error("CPU 90 以下应保持蓝")
	}
	if barColor(cBarMem, 75) != cBarMem || barColor(cBarSwap, 75) != cBarSwap {
		t.Error("内存应保持绿、交换应保持橙")
	}
	if barColor(cBarCPU, 90) != cBarAlert || barColor(cBarMem, 95) != cBarAlert || barColor(cBarSwap, 90) != cBarAlert {
		t.Error("90 以上应红")
	}
	if diskBarColor(41) != cBarMem || diskBarColor(85) != cBarSwap || diskBarColor(95) != cBarAlert {
		t.Error("磁盘条应按等级绿/橙/红")
	}
}

// 切走太久的上次采样过期，速率不算期间平均。
func TestPrevStale(t *testing.T) {
	if prevStale(2*time.Second, 2) {
		t.Error("正常间隔不应过期")
	}
	if !prevStale(60*time.Second, 2) {
		t.Error("切走一分钟应过期")
	}
	if prevStale(12*time.Second, 5) {
		t.Error("5 秒间隔 12 秒内不应过期")
	}
}

// 步进器输入解析：钳制到范围，非数字不接受。
func TestParseStepper(t *testing.T) {
	if v, ok := parseStepper("240", 30, 240); !ok || v != 240 {
		t.Errorf("240 应接受，实得 %d %v", v, ok)
	}
	if v, ok := parseStepper("999", 30, 240); !ok || v != 240 {
		t.Errorf("超上限应钳到 240，实得 %d %v", v, ok)
	}
	if v, ok := parseStepper("1", 30, 240); !ok || v != 30 {
		t.Errorf("低于下限应钳到 30，实得 %d %v", v, ok)
	}
	if _, ok := parseStepper("abc", 30, 240); ok {
		t.Error("非数字不应接受")
	}
}

// TestConnBlankClickDeselect 快速连接与连接管理器点列表空白取消选中，
// 行点击选中不被空白区吞掉。
func TestConnBlankClickDeselect(t *testing.T) {
	a := fakeApp(t)
	tt := ui.NewTester(a.connPicker, 900, 600)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("server-3"); err != nil {
		t.Fatalf("点快速连接行失败: %v", err)
	}
	tt.Frame()
	if a.selected.Peek() != "c3" {
		t.Fatalf("点行应选中 c3，实得 %q", a.selected.Peek())
	}
	tt.ClickAt(ui.Point{X: 450, Y: 540})
	tt.Frame()
	if a.selected.Peek() != "" {
		t.Fatalf("点快速连接空白应取消选中，实得 %q", a.selected.Peek())
	}
	saveTesterShot(t, "quick-deselected", tt)
	tt.Close()

	a.selected.Set("c1")
	a.connSelGroup.Set("servers")
	tw := ui.NewTester(a.connWindowView, 980, 640)
	defer tw.Close()
	tw.Frame()
	tw.Frame()
	tw.ClickAt(ui.Point{X: 500, Y: 560})
	tw.Frame()
	if a.selected.Peek() != "" || a.connSelGroup.Peek() != "" {
		t.Fatalf("点连接管理空白应取消选中，实得 selected=%q group=%q", a.selected.Peek(), a.connSelGroup.Peek())
	}
	saveTesterShot(t, "connwin-deselected", tw)
}
