package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo/ui"
)

// transferTestApp 传输编排单测环境：主线程同步执行、队列并行 1、
// 标签已装好假 SFTP 客户端（ensureFiles 直接返回）。
// testMainMu 串行化测试里同步执行的主线程闭包与信号读取。
var testMainMu sync.Mutex

func transferTestApp(t *testing.T) (*app, *tab) {
	t.Helper()
	old := runOnMain
	runOnMain = func(fn func()) {
		testMainMu.Lock()
		defer testMainMu.Unlock()
		fn()
	}
	t.Cleanup(func() { runOnMain = old })
	a := &app{
		transfers:         transfers.New(),
		transferJobs:      map[int64]*transferJob{},
		transferQueue:     transfers.NewQueue(func() int { return 1 }),
		transferList:      ui.NewSignalFunc[[]transfers.Record](nil, nil),
		finishedTransfers: ui.NewSignal(0),
		transferUndo:      ui.NewSignalFunc[[]transfers.Record](nil, nil),
	}
	tb := fakeExitedTab()
	tb.files = &files.Client{}
	tb.filesGen = 1
	return a, tb
}

func waitDone(t *testing.T, ch chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("传输迟迟不收尾")
		return nil
	}
}

func recordByName(a *app, name string) transfers.Record {
	for _, rec := range a.transfers.List() {
		if rec.Name == name {
			return rec
		}
	}
	return transfers.Record{}
}

// 排队期间换了会话：旧任务轮到时不执行，按已取消收尾。
func TestQueuedTransferOldGenCancelled(t *testing.T) {
	a, tb := transferTestApp(t)
	release := make(chan struct{})
	started := make(chan struct{})
	done1 := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "first", "/tmp/first", "/first", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			close(started)
			<-release
			return nil
		}, func(err error) { done1 <- err })
	<-started
	ran2 := make(chan struct{}, 1)
	done2 := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "second", "/tmp/second", "/second", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			ran2 <- struct{}{}
			return nil
		}, func(err error) { done2 <- err })
	// 重连换代数（新会话已装好客户端）。
	old := tb.snapshot()
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: old.sess, gen: old.gen + 1})
	tb.filesMu.Lock()
	tb.files, tb.filesGen = &files.Client{}, old.gen+1
	tb.filesMu.Unlock()
	close(release)
	if err := waitDone(t, done1); err != nil {
		t.Fatal("first:", err)
	}
	if err := waitDone(t, done2); !errors.Is(err, context.Canceled) {
		t.Fatalf("旧代数排队任务应按取消收尾，got %v", err)
	}
	select {
	case <-ran2:
		t.Fatal("旧代数任务不应执行")
	default:
	}
	if rec := recordByName(a, "second"); rec.Status != transfers.Cancelled {
		t.Fatalf("second 状态 = %v, want Cancelled", rec.Status)
	}
}

// 失败后重连再重试：用新会话的客户端，不用入队时捕获的旧客户端；
// 成功后重试入口被清理。
func TestRetryAfterReconnectUsesNewClient(t *testing.T) {
	a, tb := transferTestApp(t)
	oldFC := tb.files
	var mu sync.Mutex
	var gotFC *files.Client
	attempts := 0
	done := make(chan error, 1)
	a.queueTransfer(tb, transfers.Upload, "up", "/tmp/up", "/up", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			gotFC = fc
			if attempts == 1 {
				return errors.New("断线")
			}
			return nil
		}, func(err error) { done <- err })
	if err := waitDone(t, done); err == nil {
		t.Fatal("首次应失败")
	}
	rec := recordByName(a, "up")
	if rec.Status != transfers.Failed {
		t.Fatalf("状态 = %v, want Failed", rec.Status)
	}
	// 重连：新代数、新客户端。
	old := tb.snapshot()
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: old.sess, gen: old.gen + 1})
	newFC := &files.Client{}
	tb.filesMu.Lock()
	tb.files, tb.filesGen = newFC, old.gen+1
	tb.filesMu.Unlock()
	a.retryTransfer(rec.ID)
	// 等重试记录完成（新记录同名，取最新一条）。
	deadline := time.Now().Add(10 * time.Second)
	for {
		// 等界面列表也刷新到完成，保证后台收尾全部结束再退出测试。
		testMainMu.Lock()
		list := a.transferList.Peek()
		testMainMu.Unlock()
		if len(list) > 0 && list[0].ID != rec.ID && list[0].Status == transfers.Done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("重试未完成，最新记录 %+v", a.transfers.List()[0])
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotFC != newFC || gotFC == oldFC {
		t.Fatal("重试应注入新会话客户端")
	}
	a.transferJobsMu.Lock()
	_, oldLeft := a.transferJobs[rec.ID]
	left := len(a.transferJobs)
	a.transferJobsMu.Unlock()
	// 成功的新记录入口已删；旧失败记录的重试入口保留（界面上还能再点）。
	if left != 1 || !oldLeft {
		t.Fatalf("jobs 剩 %d（旧记录入口在=%v），want 只剩旧失败记录入口", left, oldLeft)
	}
}

// 关标签取消该标签排队+进行中全部传输，两条都按已取消收尾。
func TestCancelTabTransfersQueuedAndRunning(t *testing.T) {
	a, tb := transferTestApp(t)
	started := make(chan struct{})
	done1 := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "run", "/tmp/run", "/run", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}, func(err error) { done1 <- err })
	<-started
	done2 := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "wait", "/tmp/wait", "/wait", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			return nil
		}, func(err error) { done2 <- err })
	a.cancelTabTransfers(tb)
	if err := waitDone(t, done1); !errors.Is(err, context.Canceled) {
		t.Fatalf("进行中应取消，got %v", err)
	}
	if err := waitDone(t, done2); !errors.Is(err, context.Canceled) {
		t.Fatalf("排队中应取消，got %v", err)
	}
	for _, name := range []string{"run", "wait"} {
		if rec := recordByName(a, name); rec.Status != transfers.Cancelled {
			t.Fatalf("%s 状态 = %v, want Cancelled", name, rec.Status)
		}
	}
}

// 编辑器保存记录不可取消；普通传输可取消。
func TestStartTransferUncancellable(t *testing.T) {
	a, tb := transferTestApp(t)
	id := a.startTransfer(transfers.Upload, "edit", "内置编辑器", "/x", 3)
	a.finishTransfer(id, nil)
	rec := recordByName(a, "edit")
	if rec.Cancellable {
		t.Fatal("编辑器保存不应可取消")
	}
	done := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "dl", "/tmp/dl", "/dl", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error { return nil },
		func(err error) { done <- err })
	if err := waitDone(t, done); err != nil {
		t.Fatal(err)
	}
	if rec := recordByName(a, "dl"); !rec.Cancellable {
		t.Fatal("普通传输应可取消")
	}
}

// 清空已完成再撤销：失败记录与重试入口一起回来，撤销后真能重试；
// 清空状态下开始新传输则丢弃撤销暂存。
func TestClearFinishedUndoRestoresRetry(t *testing.T) {
	a, tb := transferTestApp(t)
	attempts := 0
	var mu sync.Mutex
	done := make(chan error, 1)
	a.queueTransfer(tb, transfers.Upload, "up", "/tmp/up", "/up", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			if attempts == 1 {
				return errors.New("断线")
			}
			return nil
		}, func(err error) { done <- err })
	if err := waitDone(t, done); err == nil {
		t.Fatal("首次应失败")
	}
	rec := recordByName(a, "up")
	a.clearFinishedTransfers()
	if len(a.transfers.List()) != 0 {
		t.Fatal("清空后应无记录")
	}
	a.transferJobsMu.Lock()
	_, inJobs := a.transferJobs[rec.ID]
	_, inUndo := a.transferUndoJobs[rec.ID]
	a.transferJobsMu.Unlock()
	if inJobs || !inUndo {
		t.Fatal("清空后重试入口应暂存撤销区")
	}
	a.undoClearTransfers()
	if len(a.transfers.List()) != 1 {
		t.Fatal("撤销后记录应回来")
	}
	a.retryTransfer(rec.ID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		testMainMu.Lock()
		list := a.transferList.Peek()
		testMainMu.Unlock()
		if len(list) > 0 && list[0].ID != rec.ID && list[0].Status == transfers.Done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("撤销后重试未完成")
		}
		time.Sleep(time.Millisecond)
	}
}

// 记录被上限淘汰后，对应重试入口被 prune，不只增不减。
func TestPruneTransferJobsEvictedRecord(t *testing.T) {
	a, tb := transferTestApp(t)
	a.transferJobs[9999] = &transferJob{tab: tb, gen: 1, cancel: func() {}}
	a.pruneTransferJobs()
	if len(a.transferJobs) != 0 {
		t.Fatal("不存在记录的 job 应被清理")
	}
}

// 自然断线（非手动、自动重连关）：排队与进行中传输都按已取消收尾。
func TestMarkExitedCancelsTransfers(t *testing.T) {
	a, tb := transferTestApp(t)
	a.activeTab = ui.NewSignal("")
	tb.exited.Set(false)
	started := make(chan struct{})
	done1 := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "run", "/tmp/run", "/run", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}, func(err error) { done1 <- err })
	<-started
	done2 := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "wait", "/tmp/wait", "/wait", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			return nil
		}, func(err error) { done2 <- err })
	a.markExitedGen(tb, tb.snapshot().gen)
	if !tb.exited.Peek() {
		t.Fatal("自然断线应进已断开态")
	}
	if err := waitDone(t, done1); !errors.Is(err, context.Canceled) {
		t.Fatalf("进行中应取消，got %v", err)
	}
	if err := waitDone(t, done2); !errors.Is(err, context.Canceled) {
		t.Fatalf("排队中应取消，got %v", err)
	}
	for _, name := range []string{"run", "wait"} {
		if rec := recordByName(a, name); rec.Status != transfers.Cancelled {
			t.Fatalf("%s 状态 = %v, want Cancelled", name, rec.Status)
		}
	}
}

// 重连后先重试传输再开文件面板：传输建客户端拿到的 home 要落到标签上。
func TestTransferBuildWritesHome(t *testing.T) {
	a, tb := transferTestApp(t)
	a.tabs = ui.NewSignalFunc([]*tab{tb}, nil)
	tb.files, tb.filesGen, tb.fileHome = nil, 0, ""
	f := &fakeFilesBuilder{release: make(chan struct{})}
	close(f.release)
	installFakeBuilder(t, f)
	done := make(chan error, 1)
	a.queueTransfer(tb, transfers.Download, "dl", "/tmp/dl", "/dl", 0,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			return nil
		}, func(err error) { done <- err })
	if err := waitDone(t, done); err != nil {
		t.Fatal(err)
	}
	if tb.fileHome != "/root" {
		t.Fatalf("fileHome = %q, want /root", tb.fileHome)
	}
}
