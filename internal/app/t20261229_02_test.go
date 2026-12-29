package app

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/credstore"
	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/pkg/sftp"
	"github.com/zalando/go-keyring"
)

// 4：转发校验错误定位到转发页字段，不被「端口」抢先。
func TestFormFieldForForward(t *testing.T) {
	if got := formFieldFor("第 1 条转发规则：监听端口不对"); got != "转发" {
		t.Fatalf("formFieldFor 转发 = %q", got)
	}
	if got := formFieldFor("代理端口不对"); got != "代理端口" {
		t.Fatalf("formFieldFor 代理端口 = %q", got)
	}
}

// 39：上传门键含 identity，不同服务器同远程路径命名空间不同；
// 同 identity 嵌套路径仍冲突。
func TestGateKeyForIdentity(t *testing.T) {
	k1 := gateKeyFor(transfers.Upload, "", "/root/a", "fp1|h:22|root")
	k2 := gateKeyFor(transfers.Upload, "", "/root/a", "fp2|h:22|root")
	ns1, p1 := gateKeyParts(k1)
	ns2, p2 := gateKeyParts(k2)
	if ns1 == ns2 || p1 != "/root/a" || p2 != "/root/a" {
		t.Fatalf("门键命名空间应带 identity: %q %q / %q %q", ns1, p1, ns2, p2)
	}
	if gateKeyFor(transfers.Download, "/tmp/a", "/root/a", "x") != "dl:/tmp/a" {
		t.Fatal("下载门键应按本地路径")
	}
	if gateKeyFor(transfers.Upload, "", "", "x") != "" {
		t.Fatal("无远程路径不应有门键")
	}
}

// 43：服务计数只认 running，原始状态透传显示。
func TestServiceCountsAndLabel(t *testing.T) {
	svcs := []monitor.Service{
		{Name: "a", State: "running"}, {Name: "b", State: "failed"},
		{Name: "c", State: "exited"}, {Name: "d", State: "inactive"},
	}
	failed, running := serviceCounts(svcs)
	if failed != 1 || running != 1 {
		t.Fatalf("counts = %d/%d, want 1/1", failed, running)
	}
	if _, _, label := serviceLabel("exited"); label != "exited" {
		t.Fatalf("原始状态应透传: %q", label)
	}
	if _, _, label := serviceLabel("running"); label != "运行中" {
		t.Fatalf("running label = %q", label)
	}
}

// 29：同目录刷新保留仍存在的选中，换目录/条目消失清掉。
func TestPreserveSel(t *testing.T) {
	entries := []files.Entry{{Name: "a.txt"}, {Name: "b.txt"}}
	if got := preserveSel("/root", "/root", "a.txt", entries); got != "a.txt" {
		t.Fatalf("同目录应保留选中: %q", got)
	}
	if got := preserveSel("/root", "/etc", "a.txt", entries); got != "" {
		t.Fatalf("换目录应清选中: %q", got)
	}
	if got := preserveSel("/root", "/root", "gone.txt", entries); got != "" {
		t.Fatalf("条目消失应清选中: %q", got)
	}
}

// 27+疑似8：cancelAll 后 reset，弹窗中心恢复可用；done 原子标记。
func TestAlertCenterReset(t *testing.T) {
	syncMainForTest(t)
	c := newAlertCenter()
	req := &alertReq{kind: alertError, title: "x", result: make(chan int, 1)}
	c.enqueue(req)
	c.cancelAll()
	if !req.done.Load() {
		t.Fatal("cancelAll 应标记 done")
	}
	select {
	case v := <-req.result:
		if v != 0 {
			t.Fatalf("cancelAll 结果 = %d", v)
		}
	default:
		t.Fatal("cancelAll 应回取消值")
	}
	c.reset()
	req2 := &alertReq{kind: alertError, title: "y"}
	c.enqueue(req2)
	c.mu.Lock()
	current := c.current
	closed := c.closed
	c.mu.Unlock()
	if closed || current != req2 {
		t.Fatalf("reset 后应可入队并显示: closed=%v current=%v", closed, current)
	}
}

// 12：done 只调用一次（重试复用同一 done 不重复触发）。
func TestOnceDone(t *testing.T) {
	n := 0
	done := onceDone(func(err error) { n++ })
	done(nil)
	done(nil)
	if n != 1 {
		t.Fatalf("done 调用 %d 次, want 1", n)
	}
	if onceDone(nil) != nil {
		t.Fatal("nil done 应保持 nil")
	}
}

// 13：retry 身份比对。
func TestRetryIdentityOK(t *testing.T) {
	if retryIdentityOK("a|h|root", "b|h|root") {
		t.Fatal("身份不一致不应重试")
	}
	if !retryIdentityOK("a|h|root", "a|h|root") || !retryIdentityOK("", "x") || !retryIdentityOK("x", "") {
		t.Fatal("一致/任一为空应放行")
	}
}

// 34：两次清空撤销记录合并去重。
func TestMergeUndoRecords(t *testing.T) {
	prev := []transfers.Record{{ID: 1}, {ID: 2}}
	removed := []transfers.Record{{ID: 2}, {ID: 3}}
	got := mergeUndoRecords(prev, removed)
	if len(got) != 3 || got[0].ID != 2 || got[1].ID != 3 || got[2].ID != 1 {
		t.Fatalf("合并结果不对: %+v", got)
	}
}

// 25：无差值基线时切网卡 rateKnown 为假；有基线为真。
func TestApplyIfaceRateKnownHasPrev(t *testing.T) {
	v := &monView{ifaces: []monitor.IfaceRate{{Name: "eth0"}}, ratesKnown: false}
	if got := applyIfaceToView(v, "eth0"); got.rateKnown {
		t.Fatal("无基线不应 rateKnown")
	}
	v.ratesKnown = true
	v.ifaces[0].RxPerSec = 10
	if got := applyIfaceToView(v, "eth0"); !got.rateKnown || got.rxRate != 10 {
		t.Fatalf("有基线应 rateKnown: %+v", got)
	}
}

// 疑似10：内存 used 钳制。
func TestClampUsedKB(t *testing.T) {
	if clampUsedKB(100, 130) != 0 || clampUsedKB(100, 30) != 70 || clampUsedKB(0, 0) != 0 {
		t.Fatal("clampUsedKB 不对")
	}
}

// 44：containsTab 存活守卫。
func TestContainsTab(t *testing.T) {
	t1, t2 := &tab{id: "1"}, &tab{id: "2"}
	if !containsTab([]*tab{t1}, t1) || containsTab([]*tab{t1}, t2) || containsTab(nil, t1) {
		t.Fatal("containsTab 不对")
	}
}

// memFilesClient 内存 SFTP 客户端（毒化/中断测试用）。
func memFilesClient(t *testing.T) *files.Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	t.Cleanup(func() { server.Close() })
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	return files.Wrap(raw)
}

// 15+17+18：操作超时交还登记后毒化真关通道，辅助 goroutine 回收，
// 新操作拿不到旧客户端。登记在启动 goroutine 前原子完成。
func TestRunFilesOpTimeoutInterrupts(t *testing.T) {
	oldGrace := opInterruptGrace
	opInterruptGrace = 20 * time.Millisecond
	defer func() { opInterruptGrace = oldGrace }()
	tb := fakeExitedTab()
	fc := memFilesClient(t)
	tb.files, tb.filesGen = fc, 1
	got, release := tb.filesClientForAcquire(tb.snapshot())
	if got != fc {
		t.Fatal("filesClientForAcquire 应取到当前客户端")
	}
	block := make(chan struct{})
	exited := make(chan struct{})
	start := time.Now()
	err := tb.runFilesOpTimeout(fc, release, 30*time.Millisecond, func() error {
		defer close(exited)
		<-block // 模拟假死连接上阻塞的 SFTP 请求
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "操作超时") {
		t.Fatalf("超时应报操作超时，got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("超时后不应久等辅助 goroutine")
	}
	if tb.filesClient() != nil {
		t.Fatal("超时毒化后新操作不应再拿到旧客户端")
	}
	if _, err := fc.ListFresh("/"); err == nil {
		t.Fatal("交还登记后毒化应真关通道打断阻塞请求")
	}
	close(block)
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("辅助 goroutine 应能退出回收")
	}
	release() // 超时已交还，defer 再调无害
}

// 17：还有登记使用时中断只毒化不关，释放才关；KeepSeq 不递增
// fileSeq（目录树超时不作废导航），普通中断递增。
func TestInterruptFilesWaitsForHolderAndSeq(t *testing.T) {
	tb := fakeExitedTab()
	fc := memFilesClient(t)
	tb.files, tb.filesGen = fc, 1
	_, release := tb.filesClientForAcquire(tb.snapshot())
	seq := tb.fileSeq.Load()
	if !tb.interruptFilesKeepSeq(fc) {
		t.Fatal("interruptFilesKeepSeq 应毒化")
	}
	if tb.fileSeq.Load() != seq {
		t.Fatal("KeepSeq 不应递增 fileSeq")
	}
	if tb.filesClient() != nil {
		t.Fatal("毒化后不应再拿到客户端")
	}
	if _, err := fc.ListFresh("/"); err != nil {
		t.Fatalf("还有登记使用时不应关通道：%v", err)
	}
	release()
	if _, err := fc.ListFresh("/"); err == nil {
		t.Fatal("最后释放后毒化客户端应关闭")
	}
	fc2 := memFilesClient(t)
	tb.files, tb.filesGen = fc2, 1
	tb.interruptFiles(fc2)
	if tb.fileSeq.Load() != seq+1 {
		t.Fatal("普通中断应递增 fileSeq 作废在途列目录")
	}
}

// 17：cleanup 超时毒化客户端打断清理，不留挂死 goroutine 占着旧连接。
func TestCleanupFilesWithTimeoutPoisons(t *testing.T) {
	oldGrace := opInterruptGrace
	opInterruptGrace = 20 * time.Millisecond
	defer func() { opInterruptGrace = oldGrace }()
	tb := fakeExitedTab()
	fc := memFilesClient(t)
	tb.files, tb.filesGen = fc, 1
	done := make(chan struct{})
	cleanupFilesWithTimeout(tb, fc, 20*time.Millisecond, func() error {
		defer close(done)
		time.Sleep(200 * time.Millisecond)
		return nil
	})
	if tb.filesClient() != nil {
		t.Fatal("清理超时应毒化客户端")
	}
	if _, err := fc.ListFresh("/"); err == nil {
		t.Fatal("无登记使用时清理超时应关通道")
	}
	<-done
}

// 23：编辑器保存/删除/重命名与上传共用同一门（identity+路径），
// 嵌套目标也串行；不同 identity 不互等；多路径一次登记。
func TestAcquireRemoteGateSerializesWithUpload(t *testing.T) {
	a := &app{}
	identity := "fp|h:22|root"
	upRelease, err := a.targetGate().acquire(context.Background(),
		gateKeyFor(transfers.Upload, "", "/root/a", identity))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := a.acquireRemoteGate(ctx, identity, "/root/a"); err == nil {
		t.Fatal("同 identity 同路径应与上传串行等待")
	}
	if _, err := a.acquireRemoteGate(ctx, identity, "/root/a/b"); err == nil {
		t.Fatal("嵌套路径应与上传串行等待")
	}
	other, err := a.acquireRemoteGate(context.Background(), "fp2|h:22|root", "/root/a")
	if err != nil {
		t.Fatalf("不同 identity 不应互等：%v", err)
	}
	other()
	upRelease()
	// 重命名新旧路径一次登记：任一被占都等。
	hold, err := a.acquireRemoteGate(context.Background(), identity, "/root/x")
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if _, err := a.acquireRemoteGate(ctx2, identity, "/root/y", "/root/x"); err == nil {
		t.Fatal("多路径任一冲突应等待")
	}
	hold()
	rel, err := a.acquireRemoteGate(context.Background(), identity, "/root/y", "/root/x")
	if err != nil {
		t.Fatal(err)
	}
	rel()
}

// 30：树加载失败不记已加载空层（可重试）、不污染 fileErr。
func TestTreeLoadFailedRetryable(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	tb := fakeExitedTab()
	tb.exited.Set(false)
	tb.tree = dirtree.New(true)
	tb.fileErr, tb.fileErrDetail = "旧错误", "旧详情"
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	a.treeLoading = map[string]bool{treeLoadingKey(tb, 1, "/root"): true}
	a.treeLoadFailed(tb, tb.snapshot(), "/root", errors.New("permission denied"))
	if tb.fileErr != "旧错误" || tb.fileErrDetail != "旧详情" {
		t.Fatalf("树失败不应污染 fileErr：%q/%q", tb.fileErr, tb.fileErrDetail)
	}
	if a.fileNotice.Peek() == "" {
		t.Fatal("树失败应给独立瞬时提示")
	}
	for _, r := range tb.tree.Rows() {
		if r.Path == "/root" && r.Loaded {
			t.Fatal("失败层不应记为已加载")
		}
	}
	if a.treeLoading[treeLoadingKey(tb, 1, "/root")] {
		t.Fatal("失败后在飞键应清除，可重试")
	}
}

// 37：连接行标签随连接状态变，connConnected 读活状态。
func TestConnRowLabelAndConnected(t *testing.T) {
	if connRowLabel("server-1", true) != "server-1，已连接" ||
		connRowLabel("server-1", false) != "server-1" {
		t.Fatal("connRowLabel 不对")
	}
	a := fakeApp(t)
	tb := fakeExitedTab() // connID c1，exited=true
	a.tabs.Set([]*tab{tb})
	if a.connConnected("c1") {
		t.Fatal("已断开不应算已连接")
	}
	tb.exited.Set(false)
	if !a.connConnected("c1") || a.connConnected("c2") {
		t.Fatal("活标签应算已连接，其他连接不算")
	}
}

// 41：占位按凭据库条目判断，副本取消补填后回来编辑明说没保存；
// 代理同理。有条目才「留空不改」。
func TestFormPlaceholdersCredCheck(t *testing.T) {
	if !strings.Contains(formPasswordPlaceholder(true, true), "还没有保存") ||
		!strings.Contains(formPasswordPlaceholder(false, true), "留空不改") ||
		formPasswordPlaceholder(false, false) != "登录密码" {
		t.Fatal("密码占位不对")
	}
	if !strings.Contains(formProxyPasswordPlaceholder(true, true), "还没有保存") ||
		!strings.Contains(formProxyPasswordPlaceholder(false, true), "留空不改") {
		t.Fatal("代理占位不对")
	}
	if !credEntryMissing(credstore.ErrNotFound) ||
		!credEntryMissing(credstore.ErrEndpointMismatch) ||
		credEntryMissing(nil) || credEntryMissing(errors.New("keyring down")) {
		t.Fatal("credEntryMissing 不对")
	}
	keyring.MockInit()
	defer keyring.MockRestore()
	a := fakeApp(t)
	c := a.cfg.Connections[0]
	c.ProxyType, c.ProxyHost, c.ProxyPort, c.ProxyUser = store.ProxySocks5, "127.0.0.1", 7890, "pu"
	a.openForm(&c, "")
	if !a.formNeedsPassword || !a.formNeedsProxyPassword {
		t.Fatal("凭据库没条目时占位应明说没保存（密码+代理）")
	}
	if err := credstore.SetBound(c.ID, connEndpoint(c), "pw"); err != nil {
		t.Fatal(err)
	}
	if err := credstore.SetProxyBound(c.ID, proxyEndpoint(c), "pp"); err != nil {
		t.Fatal(err)
	}
	a.openForm(&c, "")
	if a.formNeedsPassword || a.formNeedsProxyPassword {
		t.Fatal("凭据库有条目时不应报没保存")
	}
}
