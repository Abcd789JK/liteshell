package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/pkg/sftp"
)

// runSyncMain 单测里同步执行主线程闭包：串行化且可重入
// （闭包里再弹弹窗/刷新会嵌套 runOnMain，真主线程是内联执行的）。
var mainOwner atomic.Int64

func goroutineID() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := strings.Fields(string(buf[:n]))
	if len(fields) < 2 {
		return 0
	}
	id, _ := strconv.ParseInt(fields[1], 10, 64)
	return id
}

func runSyncMain(fn func()) {
	id := goroutineID()
	if mainOwner.Load() == id {
		fn()
		return
	}
	testMainMu.Lock()
	mainOwner.Store(id)
	defer func() {
		mainOwner.Store(0)
		testMainMu.Unlock()
	}()
	fn()
}

// syncMainForTest 主线程闭包同步执行，弹窗与回写在单测里可观察。
func syncMainForTest(t *testing.T) {
	t.Helper()
	old := runOnMain
	runOnMain = runSyncMain
	// 恢复前先拿主线程锁：在途闭包跑完才换回，不与后台读全局竞态。
	// 用例本身仍要等自己的完成信号（waitFor 锁内判条件给 happens-before）。
	t.Cleanup(func() {
		testMainMu.Lock()
		runOnMain = old
		testMainMu.Unlock()
	})
}

// alertAppForTest 让 recoverPanic/错误弹窗进可观察的弹窗中心，不碰原生弹窗。
func alertAppForTest(t *testing.T, a *app) {
	t.Helper()
	if a.alertsMain == nil {
		a.alertsMain = newAlertCenter()
	}
	old := currentApp.Swap(a)
	t.Cleanup(func() { currentApp.Store(old) })
}

// waitFor 条件在主线程锁内判：与后台经 runSyncMain 的回写串行化，
// 读 Signal/标签字段不竞态；条件成立即与回写建立 happens-before。
// cond 里不要再拿 testMainMu（已在锁内）。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ok := false
		runSyncMain(func() { ok = cond() })
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("等不到：%s", what)
}

// C1：beginReconnect 时旧 SFTP 必须已关，显示已断开时不能再走旧会话。
func TestBeginReconnectClosesFiles(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	tb.files, tb.filesGen = &files.Client{}, 1
	a.tabs.Set([]*tab{tb})
	if _, _, ok := a.beginReconnect(tb, 0); !ok {
		t.Fatal("应能开始重连")
	}
	if tb.filesClient() != nil {
		t.Fatal("重连开始后旧 SFTP 客户端应已关闭")
	}
}

// C1：自然断线与手动断开对齐：关 sess/fc、作废快照；
// 自动重连仍能排上，排上后 beginReconnect 仍可开始。
func TestMarkExitedClosesSessionAndSchedulesAuto(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	a.settings.AutoReconnect = true
	tb := fakeExitedTab()
	tb.exited.Set(false)
	tb.files, tb.filesGen = &files.Client{}, 1
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set("")
	a.markExitedGen(tb, 1)
	if !tb.exited.Peek() {
		t.Fatal("自然断线应进已断开态")
	}
	if tb.snapshot().sess != nil {
		t.Fatal("自然断线后快照 sess 应已作废清空")
	}
	if tb.filesClient() != nil {
		t.Fatal("自然断线后旧 SFTP 应已关闭")
	}
	if tb.autoAttemptNow() != 1 {
		t.Fatalf("应排自动重连第 1 次，autoAttempt=%d", tb.autoAttemptNow())
	}
	// 自动重连计时到点走 beginReconnect：旧会话已关也不影响开始。
	if _, _, ok := a.beginReconnect(tb, 1); !ok {
		t.Fatal("断线关旧会话后自动重连应能开始")
	}
	a.finishReconnectFailure(tb, "超时", 1)
	if _, _, ok := a.beginReconnect(tb, 2); !ok {
		t.Fatal("失败后下一轮自动重连应能开始")
	}
}

// C6：SFTP 构建 panic 后登记必须清掉，下一次 ensureFiles 能重新构建，
// 不能每次都等满超时。
func TestEnsureFilesBuildPanicClearsRegistration(t *testing.T) {
	syncMainForTest(t)
	a := &app{}
	alertAppForTest(t, a)
	oldTimeout := ensureFilesTimeout
	ensureFilesTimeout = 300 * time.Millisecond
	t.Cleanup(func() { ensureFilesTimeout = oldTimeout })
	calls := 0
	oldBuild := buildFilesClient
	buildFilesClient = func(snap sessSnap) (*files.Client, string, error) {
		calls++
		if calls == 1 {
			panic("构建炸了")
		}
		return &files.Client{}, "/root", nil
	}
	t.Cleanup(func() { buildFilesClient = oldBuild })
	tb := fakeExitedTab()
	snap := tb.snapshot()
	if _, _, err := a.ensureFiles(tb, snap); err == nil {
		t.Fatal("构建 panic 应返回错误")
	}
	tb.filesMu.Lock()
	build := tb.filesBuild
	tb.filesMu.Unlock()
	if build != nil {
		t.Fatal("构建 panic 后登记应已清掉")
	}
	fc, _, err := a.ensureFiles(tb, snap)
	if err != nil || fc == nil {
		t.Fatalf("第二次应重新构建成功：fc=%v err=%v", fc, err)
	}
	if calls != 2 {
		t.Fatalf("构建次数 = %d, want 2", calls)
	}
}

// C8：旧代数目录树加载在飞时重连，新代数同目录加载不能被旧键挡住。
func TestLoadTreeChildrenNewGenNotBlockedByOld(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	f := &fakeFilesBuilder{release: make(chan struct{})} // 不放行，旧加载一直在飞
	installFakeBuilder(t, f)
	tb := fakeExitedTab()
	tb.tree = dirtree.New(true)
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.loadTreeChildren(tb, "/root")
	waitFor(t, "旧代数构建开始", func() bool { return f.count() == 1 })
	// 重连换代数，新会话同目录再加载。
	old := tb.snapshot()
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: old.sess, gen: old.gen + 1})
	a.loadTreeChildren(tb, "/root")
	waitFor(t, "新代数构建开始", func() bool { return f.count() == 2 })
	// 放行并等两轮加载都收尾，不留 goroutine 到后面的用例。
	close(f.release)
	waitFor(t, "目录树加载收尾", func() bool { return len(a.treeLoading) == 0 })
}

// C10：closeFilesIf 超时重置要作废在途列目录序号。
func TestCloseFilesIfBumpsFileSeq(t *testing.T) {
	tb := fakeExitedTab()
	fc := &files.Client{}
	tb.files, tb.filesGen = fc, 1
	seq := tb.fileSeq.Load()
	tb.closeFilesIf(fc)
	if tb.filesClient() != nil {
		t.Fatal("应关掉指定客户端")
	}
	if tb.fileSeq.Load() == seq {
		t.Fatal("closeFilesIf 应递增 fileSeq 作废在途列目录")
	}
	// 不是当前客户端时不动序号、不误关。
	fc2 := &files.Client{}
	tb.files, tb.filesGen = fc2, 1
	seq = tb.fileSeq.Load()
	tb.closeFilesIf(&files.Client{})
	if tb.filesClient() != fc2 || tb.fileSeq.Load() != seq {
		t.Fatal("closeFilesIf 不应误关别的客户端")
	}
}

// C2：编辑器打开后重连换了会话，保存不能写到新会话。
func TestEditorSaveStaleGenDoesNotWrite(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	alertAppForTest(t, a)
	tb := fakeExitedTab()
	// 标签已是新代数且装了新客户端；编辑器是旧代数打开的（gen 未记录时为 0）。
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 2})
	tb.files, tb.filesGen = &files.Client{}, 2
	ed := &editorWin{
		app: a, tab: tb, gen: 1, name: "a.txt", remote: "/root/a.txt",
		buf: editor.NewBuffer("hello"), status: ui.NewSignal("已打开"),
		alerts: newAlertCenter(),
	}
	ed.save(false)
	waitFor(t, "保存被拒状态", func() bool {
		return !ed.saving.Load() &&
			(strings.Contains(ed.status.Peek(), "已切换") ||
				strings.Contains(ed.status.Peek(), "已断开"))
	})
	if len(a.transfers.List()) != 0 {
		t.Fatal("代数不一致时不应登记传输/写远程")
	}
}

// C1：拨号失败时 attempt 拥有的旧会话被收尾（残留 SFTP 关掉），可重试。
func TestReconnectDialFailureDisposesOld(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	alertAppForTest(t, a)
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})
	a.reconnectDial = func(store.Connection) (*sshconn.Session, sshconn.Config, error) {
		tb.filesMu.Lock()                           // files 字段只在 filesMu 内写，同生产口径
		tb.files, tb.filesGen = &files.Client{}, 99 // 模拟拨号期间残留客户端
		tb.filesMu.Unlock()
		return nil, sshconn.Config{}, errors.New("dial tcp: connection refused")
	}
	a.reconnectTabAttempt(tb, 0)
	// 等到失败弹窗也泵完（回写闭包最后一步），后台不再有尾随回写。
	waitFor(t, "重连失败收尾", func() bool {
		if tb.reconnectingNow() {
			return false
		}
		a.alertsMain.mu.Lock()
		defer a.alertsMain.mu.Unlock()
		return a.alertsMain.current != nil
	})
	if tb.filesClient() != nil {
		t.Fatal("拨号失败后旧/残留 SFTP 应已关闭")
	}
	// beginReconnect 是主线程函数，单测同语义在主线程锁内调。
	canRetry := false
	runSyncMain(func() { _, _, canRetry = a.beginReconnect(tb, 0) })
	if !canRetry {
		t.Fatal("失败后应可重试重连")
	}
}

// C2：意图代数已过期入队，执行前按已取消收尾且不执行、不落新会话。
func TestQueueTransferStaleExpectGenCancelled(t *testing.T) {
	a, tb := transferTestApp(t)
	// 意图在 gen1 产生，确认期间重连到 gen2。
	old := tb.snapshot()
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: old.sess, gen: 2})
	tb.files, tb.filesGen = &files.Client{}, 2
	ran := make(chan struct{}, 1)
	done := make(chan error, 1)
	a.queueTransfer(tb, 1, transfers.Upload, "up", "/tmp/up", "/up", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			ran <- struct{}{}
			return nil
		}, func(err error) { done <- err })
	err := waitDone(t, done)
	if !isStaleErr(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("过期意图应按已取消收尾，got %v", err)
	}
	select {
	case <-ran:
		t.Fatal("过期意图不应执行")
	default:
	}
	if rec := recordByName(a, "up"); rec.Status != transfers.Cancelled {
		t.Fatalf("记录状态 = %v, want Cancelled", rec.Status)
	}
}

// S13：弹窗绑定标签与代数，执行时会话已换则取消不操作。
func TestFileDialogsBindTabAndGen(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	alertAppForTest(t, a)
	tb := fakeExitedTab()
	tb.exited.Set(false)
	tb.files, tb.filesGen = &files.Client{}, 1
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.openNameIn(tb, "mkdir", "", "/root")
	if a.nameTab != tb || a.nameGen != 1 {
		t.Fatal("新建弹窗应绑定打开时标签与代数")
	}
	a.askDelete(tb, files.Entry{Name: "x"}, "/root")
	if a.delTab != tb || a.delGen != 1 {
		t.Fatal("删除弹窗应绑定打开时标签与代数")
	}
	a.askRm(tb, "/root/x")
	if a.rmTab != tb || a.rmGen != 1 {
		t.Fatal("快速删除弹窗应绑定打开时标签与代数")
	}
	a.openChmodIn(tb, files.Entry{Name: "x", Mode: 0o644}, "/root")
	if a.chmodTab != tb || a.chmodGen != 1 {
		t.Fatal("权限弹窗应绑定打开时标签与代数")
	}
	// 重连换代数后提交新建：取消并提示，不对新会话操作。
	a.nameInput.Set("newdir")
	old := tb.snapshot()
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: old.sess, gen: 2})
	tb.files, tb.filesGen = &files.Client{}, 2
	a.submitName()
	if a.nameOpen.Peek() {
		t.Fatal("过期提交应关弹窗")
	}
	a.alertsMain.mu.Lock()
	cur := a.alertsMain.current
	a.alertsMain.mu.Unlock()
	if cur == nil || cur.title != "操作已取消" {
		t.Fatalf("过期提交应提示已取消，current=%+v", cur)
	}
	// 权限同样。
	a.doChmod()
	if a.chmodOpen.Peek() {
		t.Fatal("过期权限提交应关弹窗")
	}
}

// C3：tabs 切片拷贝新 backing，旧切片不被原地改（监控并发读安全）。
func TestTabsSliceCopyOnWrite(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	t1 := &tab{id: "t1", exited: ui.NewSignal(false)}
	t2 := &tab{id: "t2", exited: ui.NewSignal(false)}
	t3 := &tab{id: "t3", exited: ui.NewSignal(false)}
	old := make([]*tab, 2, 8)
	old[0], old[1] = t1, t2
	a.tabs.Set(old)
	a.addTab(t3)
	if len(old) != 2 || old[0] != t1 || old[1] != t2 {
		t.Fatal("addTab 不应原地改旧切片")
	}
	if got := a.tabs.Peek(); len(got) != 3 || got[2] != t3 {
		t.Fatalf("addTab 后 tabs = %v", got)
	}
	before := a.tabs.Peek()
	a.closeTab(t2)
	if len(before) != 3 || before[1] != t2 {
		t.Fatal("closeTab 不应原地改旧切片")
	}
	if got := a.tabs.Peek(); len(got) != 2 || got[0] != t1 || got[1] != t3 {
		t.Fatalf("closeTab 后 tabs = %v", got)
	}
}

// C4：关窗收尾取消传输、唤醒 ask/手输、作废标签，之后完成回调不装回。
func TestShutdownCancelsAndWakes(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	alertAppForTest(t, a)
	tb := fakeExitedTab()
	tb.exited.Set(false)
	tb.files, tb.filesGen = &files.Client{}, 1
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	autoGen := tb.autoGen
	started := make(chan struct{})
	done := make(chan error, 1)
	a.queueTransfer(tb, 1, transfers.Download, "dl", "/tmp/dl", "/dl", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}, func(err error) { done <- err })
	<-started
	askDone := make(chan int, 1)
	go func() {
		askDone <- a.alertsMain.ask(&alertReq{kind: alertConfirm, title: "确认？",
			buttons: []alertButton{{label: "取消"}, {label: "确定"}}})
	}()
	pwDone := make(chan string, 1)
	go func() {
		pw, _, _ := a.promptPassword("输入密码", "测试")
		pwDone <- pw
	}()
	waitFor(t, "弹窗与手输就绪", func() bool {
		a.alertsMain.mu.Lock()
		cur := a.alertsMain.current
		a.alertsMain.mu.Unlock()
		open := a.pwPromptOpen.Peek()
		return cur != nil && open
	})
	runSyncMain(a.shutdown) // 真机 OnClosed 在主线程，单测同语义
	if err := waitDone(t, done); !errors.Is(err, context.Canceled) {
		t.Fatalf("关窗应取消传输，got %v", err)
	}
	select {
	case v := <-askDone:
		if v != 0 {
			t.Fatalf("关窗 ask 应回取消 0，got %d", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("关窗后 ask 仍阻塞")
	}
	select {
	case pw := <-pwDone:
		if pw != "" {
			t.Fatalf("关窗手输应回取消，got %q", pw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("关窗后手输仍阻塞")
	}
	if !tb.snapshot().closed || tb.filesClient() != nil {
		t.Fatal("关窗后标签应作废且 SFTP 关闭")
	}
	if tb.autoGen == autoGen {
		t.Fatal("关窗应作废自动重连计时")
	}
	if a.tabAlive(tb) {
		t.Fatal("关窗后 tabAlive 应为假")
	}
	runSyncMain(a.shutdown) // 重复调用安全
	if got := a.alertsMain.ask(&alertReq{title: "x", buttons: []alertButton{{label: "取消"}}}); got != 0 {
		t.Fatal("关窗后 ask 应立即回取消")
	}
	if pw, _, _ := a.promptPassword("输入密码", "测试"); pw != "" {
		t.Fatal("关窗后手输应立即回取消")
	}
	// 关窗后拨号完成开标签：不装回。
	nt := &tab{id: "t9", exited: ui.NewSignal(false)}
	nt.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	a.addTab(nt)
	if len(a.tabs.Peek()) != 1 || !nt.snapshot().closed {
		t.Fatal("关窗后 addTab 不应装回且应作废新标签")
	}
}

// C5：监控状态代数变整份重置。
func TestMonStateEnsureGenResets(t *testing.T) {
	st := &monState{}
	st.ensureGen(1, 60)
	st.hasPrev = true
	st.fails = 5
	st.lastGood = &monView{host: "old"}
	st.disks = nil
	st.ensureGen(1, 60)
	if !st.hasPrev || st.fails != 5 || st.lastGood == nil {
		t.Fatal("同代数不应重置")
	}
	st.ensureGen(2, 60)
	if st.gen != 2 || st.hasPrev || st.fails != 0 || st.lastGood != nil ||
		len(st.hists) != 0 || st.latHist == nil || !st.diskAt.IsZero() {
		t.Fatalf("换代数应整份重置：%+v", st)
	}
}

// C6：panic 清理先跑再抛出；正常返回不跑。
func TestPanicCleanupRunsOnlyOnPanic(t *testing.T) {
	ran := 0
	func() {
		defer panicCleanup(func() { ran++ })
	}()
	if ran != 0 {
		t.Fatal("正常返回不应跑 panic 清理")
	}
	func() {
		defer func() { _ = recover() }()
		defer panicCleanup(func() { ran++ })
		panic("boom")
	}()
	if ran != 1 {
		t.Fatal("panic 时应跑清理")
	}
}

// C6/C9：列目录内部 panic 转错误，加载态清掉不永真。
func TestLoadDirPanicClearsLoading(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	alertAppForTest(t, a)
	tb := fakeExitedTab()
	tb.exited.Set(false)
	tb.fileDir = "/root"
	tb.files, tb.filesGen = &files.Client{}, 1 // List 会 panic（无底层客户端）
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.loadDirModeMain(tb, "/root", navFresh)
	waitFor(t, "加载态清掉", func() bool { return !tb.fileLoading && tb.fileErr != "" })
}

// C7：传输取消穿透 ensureFiles 等待，不等满构建超时。
func TestQueueTransferCancelDuringEnsureFiles(t *testing.T) {
	a, tb := transferTestApp(t)
	tb.files, tb.filesGen = nil, 0
	f := &fakeFilesBuilder{release: make(chan struct{})}
	installFakeBuilder(t, f)
	done := make(chan error, 1)
	a.queueTransfer(tb, 0, transfers.Download, "dl", "/tmp/dl", "/dl", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			return nil
		}, func(err error) { done <- err })
	waitFor(t, "构建开始", func() bool { return f.count() == 1 })
	a.cancelTabTransfers(tb)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应按已取消收尾，got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消后仍卡在 ensureFiles 等待")
	}
	// 构建登记保留：放行后客户端照常安装，下次可用。
	close(f.release)
	waitFor(t, "构建迟到安装", func() bool { return tb.filesClient() != nil })
}

// C7：tarLocalDirCtx 取消立即停；正常打包可用。清理带超时不拖住。
func TestTarLocalDirCtxCancelAndCleanupTimeout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tarLocalDirCtx(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消打包应回 context.Canceled，got %v", err)
	}
	archive, err := tarLocalDirCtx(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(archive)
	if _, err := os.Stat(archive); err != nil {
		t.Fatal("正常打包应产出临时包")
	}
	start := time.Now()
	cleanupWithTimeout(10*time.Millisecond, func() error {
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if time.Since(start) > 150*time.Millisecond {
		t.Fatal("清理超时应按时返回")
	}
}

// C9：一次性命令登记可被断开取消；复制代数变后不能粘贴。
func TestOneOffCancelAndPasteGen(t *testing.T) {
	a, tb := transferTestApp(t)
	ctx, done := a.startOneOff(tb, 1)
	defer done()
	a.cancelTabTransfers(tb)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("断开应取消一次性命令")
	}
	a.fileClipTab, a.fileClipGen, a.fileClipPath, a.fileClipName = tb, 1, "/root/a.txt", "a.txt"
	if !a.canPaste(tb) {
		t.Fatal("同代数应可粘贴")
	}
	old := tb.snapshot()
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: old.sess, gen: 2})
	if a.canPaste(tb) {
		t.Fatal("重连后不应粘贴旧机器路径")
	}
}

// C10：毒化客户端摘下但在途使用期间不关，用完才关。
func TestPoisonFilesWaitsForInFlightUse(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	fc := files.Wrap(raw)
	tb := fakeExitedTab()
	tb.files, tb.filesGen = fc, 1
	release := tb.acquireFilesUse(fc)
	tb.poisonFiles(fc)
	if tb.filesClient() != nil {
		t.Fatal("毒化后新操作不应再拿到该客户端")
	}
	if _, err := fc.ListFresh("/"); err != nil {
		t.Fatalf("在途使用期间毒化客户端不应被关：%v", err)
	}
	release()
	if _, err := fc.ListFresh("/"); err == nil {
		t.Fatal("在途用完后毒化客户端应已关闭")
	}
}
