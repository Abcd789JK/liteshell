package files

import (
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// countingLister 数 List 请求（opendir）和分批次数（ListAt），
// 每批加一点延迟模拟往返。
type countingLister struct {
	inner   sftp.FileLister
	opens   atomic.Int64
	batches atomic.Int64
}

type countingAt struct {
	inner sftp.ListerAt
	owner *countingLister
}

func (c *countingAt) ListAt(out []os.FileInfo, off int64) (int, error) {
	c.owner.batches.Add(1)
	time.Sleep(15 * time.Millisecond)
	return c.inner.ListAt(out, off)
}

func (c *countingLister) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if r.Method == "List" {
		c.opens.Add(1)
	}
	la, err := c.inner.Filelist(r)
	if err != nil || r.Method != "List" {
		return la, err
	}
	return &countingAt{inner: la, owner: c}, nil
}

func TestDirCache(t *testing.T) {
	handlers := sftp.InMemHandler()
	counter := &countingLister{inner: handlers.FileList}
	handlers.FileList = counter
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, handlers)
	go server.Serve()
	defer server.Close()
	raw, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	c := Wrap(raw)
	defer c.Close()
	if err := c.Mkdir("/work"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 250; i++ {
		if err := c.CreateFile(fmt.Sprintf("/work/f%03d.txt", i)); err != nil {
			t.Fatal(err)
		}
	}
	counter.opens.Store(0)
	counter.batches.Store(0)

	start := time.Now()
	entries, err := c.List("/work")
	first := time.Since(start)
	if err != nil || len(entries) != 250 {
		t.Fatalf("首次 List = %d, %v", len(entries), err)
	}
	if counter.opens.Load() != 1 {
		t.Fatalf("首次 opendir = %d, want 1", counter.opens.Load())
	}
	t.Logf("首次 List: opendir=1 分批=%d 耗时=%v", counter.batches.Load(), first)

	start = time.Now()
	if _, err := c.List("/work"); err != nil {
		t.Fatal(err)
	}
	cached := time.Since(start)
	if counter.opens.Load() != 1 {
		t.Fatalf("回访应命中缓存，opendir = %d", counter.opens.Load())
	}
	t.Logf("缓存命中耗时=%v（无请求）", cached)
	if cached >= first {
		t.Errorf("缓存命中 %v 不比首次 %v 快", cached, first)
	}
	if _, ok := c.Cached("/work"); !ok {
		t.Error("Cached 应命中")
	}

	// 并发同目录合并成一次请求。
	c.Invalidate("/work")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.List("/work"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if counter.opens.Load() != 2 {
		t.Fatalf("并发合并后 opendir = %d, want 2", counter.opens.Load())
	}

	// 手动刷新真列。
	if _, err := c.ListFresh("/work"); err != nil {
		t.Fatal(err)
	}
	if counter.opens.Load() != 3 {
		t.Fatalf("ListFresh 后 opendir = %d, want 3", counter.opens.Load())
	}

	// 增删改失效：建子目录后回访真列且看得到。
	if err := c.Mkdir("/work/sub"); err != nil {
		t.Fatal(err)
	}
	entries, err = c.List("/work")
	if err != nil || counter.opens.Load() != 4 {
		t.Fatalf("失效后 List opendir = %d, %v", counter.opens.Load(), err)
	}
	found := false
	for _, e := range entries {
		if e.Name == "sub" && e.IsDir {
			found = true
		}
	}
	if !found {
		t.Error("新建子目录不在列表里")
	}

	// 失败不缓存：两次都发请求。
	if _, err := c.List("/nope"); err == nil {
		t.Fatal("不存在目录应报错")
	}
	if _, err := c.List("/nope"); err == nil {
		t.Fatal("不存在目录应报错")
	}
	if counter.opens.Load() != 6 {
		t.Fatalf("失败两次 opendir = %d, want 6", counter.opens.Load())
	}
	if _, ok := c.Cached("/nope"); ok {
		t.Error("失败结果不该进缓存")
	}

	// TTL 过期真列。
	base := time.Now()
	c.now = func() time.Time { return base.Add(dirCacheTTL + time.Second) }
	if _, err := c.List("/work"); err != nil {
		t.Fatal(err)
	}
	if counter.opens.Load() != 7 {
		t.Fatalf("TTL 过期后 opendir = %d, want 7", counter.opens.Load())
	}
}
