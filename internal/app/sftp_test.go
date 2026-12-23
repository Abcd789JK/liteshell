package app

import (
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/pkg/sftp"
)

func TestDupUploadIndex(t *testing.T) {
	jobs := []uploadJob{
		{local: "/a/config.yaml", remote: "/root/config.yaml"},
		{local: "/a/app.log", remote: "/root/app.log"},
	}
	if got := dupUploadIndex(jobs, "/root/config.yaml"); got != 0 {
		t.Errorf("重名下标 = %d, want 0", got)
	}
	if got := dupUploadIndex(jobs, "/root/other.txt"); got != -1 {
		t.Errorf("无重名 = %d, want -1", got)
	}
	if got := dupUploadIndex(nil, "/root/config.yaml"); got != -1 {
		t.Errorf("空批 = %d, want -1", got)
	}
}

// 后台操作捕获客户端后与关闭并发：不竞态、不空指针，
// 关闭后取不到客户端，在途列目录序号被作废。
func TestFilesClientConcurrentClose(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	tab := &tab{files: files.Wrap(raw)}
	seq := tab.fileSeq.Load()
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if fc := tab.filesClient(); fc != nil {
					fc.Exists("/nope")
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		tab.closeFiles()
	}()
	wg.Wait()
	if tab.filesClient() != nil {
		t.Fatal("关闭后不应再取到客户端")
	}
	if tab.fileSeq.Load() == seq {
		t.Fatal("关闭应作废在途列目录序号")
	}
}

// 假构建器：channel 卡住手动放行，计数构建次数。
type fakeFilesBuilder struct {
	mu      sync.Mutex
	calls   int
	release chan struct{}
	clients []*files.Client
}

func (f *fakeFilesBuilder) build(snap sessSnap) (*files.Client, string, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	<-f.release
	c := &files.Client{}
	f.mu.Lock()
	f.clients = append(f.clients, c)
	f.mu.Unlock()
	return c, "/root", nil
}

func (f *fakeFilesBuilder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func installFakeBuilder(t *testing.T, f *fakeFilesBuilder) {
	t.Helper()
	old := buildFilesClient
	buildFilesClient = f.build
	t.Cleanup(func() { buildFilesClient = old })
}

// 同代数并发首建只构建一次，等待者拿到同一客户端。
func TestEnsureFilesDedupSameGen(t *testing.T) {
	f := &fakeFilesBuilder{release: make(chan struct{})}
	installFakeBuilder(t, f)
	a := &app{}
	tb := fakeExitedTab()
	snap := tb.snapshot()
	results := make(chan *files.Client, 2)
	for range 2 {
		go func() {
			fc, _, err := a.ensureFiles(tb, snap)
			if err != nil {
				t.Error(err)
			}
			results <- fc
		}()
	}
	// 等构建开始后放行（构建计数为 1 才说明已登记）。
	for f.count() == 0 {
		runtime.Gosched()
	}
	close(f.release)
	c1, c2 := <-results, <-results
	if c1 == nil || c1 != c2 {
		t.Fatal("并发首建应拿到同一客户端")
	}
	if f.count() != 1 {
		t.Fatalf("构建次数 = %d, want 1", f.count())
	}
	if tb.filesClient() != c1 || tb.filesGen != snap.gen {
		t.Fatal("客户端应已安装且代数正确")
	}
}

// 旧代数构建迟到返回不安装；新一轮构建登记不被旧完成清除。
func TestEnsureFilesLateOldGenNotInstalled(t *testing.T) {
	f := &fakeFilesBuilder{release: make(chan struct{})}
	installFakeBuilder(t, f)
	a := &app{}
	tb := fakeExitedTab()
	oldSnap := tb.snapshot()
	oldDone := make(chan error, 1)
	go func() {
		_, _, err := a.ensureFiles(tb, oldSnap)
		oldDone <- err
	}()
	for f.count() == 0 {
		runtime.Gosched()
	}
	// 重连：代数递增，新会话快照。
	tb.invalidateSnap(false)
	newSnap := sessSnap{sess: oldSnap.sess, gen: oldSnap.gen + 1}
	tb.storeSnap(newSnap)
	newDone := make(chan *files.Client, 1)
	go func() {
		fc, _, err := a.ensureFiles(tb, newSnap)
		if err != nil {
			t.Error(err)
		}
		newDone <- fc
	}()
	for f.count() < 2 {
		runtime.Gosched()
	}
	close(f.release) // 两轮构建都放行，旧的先完成也不能清新登记
	if err := <-oldDone; err == nil {
		t.Fatal("旧代数构建迟到应报错不安装")
	}
	fc := <-newDone
	if fc == nil || tb.filesClient() != fc || tb.filesGen != newSnap.gen {
		t.Fatal("新代数客户端应正常安装")
	}
}

// 等待超时后重复触发加入同一次构建，不积累构建 goroutine；
// 构建最终完成后下一次调用拿到已安装客户端。
func TestEnsureFilesWaiterTimeoutJoinsSameBuild(t *testing.T) {
	f := &fakeFilesBuilder{release: make(chan struct{})}
	installFakeBuilder(t, f)
	oldTimeout := ensureFilesTimeout
	ensureFilesTimeout = 50 * time.Millisecond
	t.Cleanup(func() { ensureFilesTimeout = oldTimeout })
	a := &app{}
	tb := fakeExitedTab()
	snap := tb.snapshot()
	if _, _, err := a.ensureFiles(tb, snap); err == nil {
		t.Fatal("构建卡住时等待应超时")
	}
	if _, _, err := a.ensureFiles(tb, snap); err == nil {
		t.Fatal("第二次等待也应超时")
	}
	if f.count() != 1 {
		t.Fatalf("构建次数 = %d, want 1（不积累）", f.count())
	}
	close(f.release)
	// 等构建完成安装后再调用，应直接拿到现成客户端。
	for tb.filesClient() == nil {
		runtime.Gosched()
	}
	fc, _, err := a.ensureFiles(tb, snap)
	if err != nil || fc == nil {
		t.Fatalf("构建完成后应拿到客户端: %v", err)
	}
	if f.count() != 1 {
		t.Fatalf("构建次数 = %d, want 1", f.count())
	}
}

// 构建期间关标签：迟到客户端不安装，登记清掉。
func TestEnsureFilesCloseTabDuringBuild(t *testing.T) {
	f := &fakeFilesBuilder{release: make(chan struct{})}
	installFakeBuilder(t, f)
	a := &app{}
	tb := fakeExitedTab()
	snap := tb.snapshot()
	done := make(chan error, 1)
	go func() {
		_, _, err := a.ensureFiles(tb, snap)
		done <- err
	}()
	for f.count() == 0 {
		runtime.Gosched()
	}
	tb.invalidateSnap(true) // 关标签
	close(f.release)
	if err := <-done; err == nil {
		t.Fatal("关标签后构建迟到应报错")
	}
	if tb.filesClient() != nil {
		t.Fatal("关标签后不应安装客户端")
	}
	tb.filesMu.Lock()
	build := tb.filesBuild
	tb.filesMu.Unlock()
	if build != nil {
		t.Fatal("构建登记应已清掉")
	}
}

// 旧代数延迟任务迟到调 ensureFiles：不关新客户端、不覆盖构建登记。
func TestEnsureFilesStaleSnapKeepsNewClient(t *testing.T) {
	f := &fakeFilesBuilder{release: make(chan struct{})}
	close(f.release)
	installFakeBuilder(t, f)
	a := &app{}
	tb := fakeExitedTab()
	oldSnap := tb.snapshot()
	// 重连到新代数，新客户端与构建登记都已就位。
	tb.invalidateSnap(false)
	tb.storeSnap(sessSnap{sess: oldSnap.sess, gen: oldSnap.gen + 1})
	newFC := &files.Client{}
	call := &filesBuildCall{gen: oldSnap.gen + 1, done: make(chan struct{})}
	tb.filesMu.Lock()
	tb.files, tb.filesGen, tb.filesBuild = newFC, oldSnap.gen+1, call
	tb.filesMu.Unlock()
	if _, _, err := a.ensureFiles(tb, oldSnap); err == nil {
		t.Fatal("旧代数调用应报已断开")
	}
	tb.filesMu.Lock()
	defer tb.filesMu.Unlock()
	if tb.files != newFC || tb.filesGen != oldSnap.gen+1 {
		t.Fatal("新代数客户端不应被旧任务关掉")
	}
	if tb.filesBuild != call {
		t.Fatal("构建登记不应被旧任务覆盖")
	}
	if f.count() != 0 {
		t.Fatal("旧代数调用不应触发构建")
	}
}

// 首次列目录 home 还没就绪时回退根目录，不列「.」。
func TestResolveLoadDirFallback(t *testing.T) {
	if got := resolveLoadDir("", "", ""); got != "/" {
		t.Errorf("全空 = %q, want /", got)
	}
	if got := resolveLoadDir("", "", "/root"); got != "/root" {
		t.Errorf("只有 home = %q, want /root", got)
	}
	if got := resolveLoadDir("", "/srv", "/root"); got != "/srv" {
		t.Errorf("终端目录优先 = %q, want /srv", got)
	}
	if got := resolveLoadDir("/etc", "/srv", "/root"); got != "/etc" {
		t.Errorf("显式目录优先 = %q, want /etc", got)
	}
}
