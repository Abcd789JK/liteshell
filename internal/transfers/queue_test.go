package transfers

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitFor 轮询条件，超时失败。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("超时等待: %s", what)
}

func TestQueueConcurrencyLimit(t *testing.T) {
	q := NewQueue(func() int { return 3 })
	var cur, peak atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := q.Run(func() error {
				n := cur.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				time.Sleep(30 * time.Millisecond)
				cur.Add(-1)
				return nil
			})
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		}()
	}
	wg.Wait()
	if peak.Load() > 3 {
		t.Fatalf("并发峰值超过上限 3: %d", peak.Load())
	}
	if peak.Load() != 3 {
		t.Fatalf("应真正并行跑满 3 个，峰值: %d", peak.Load())
	}
	if q.Running() != 0 || q.Waiting() != 0 {
		t.Fatalf("跑完应归零: running=%d waiting=%d", q.Running(), q.Waiting())
	}
}

func TestQueueRunningWaitingCounts(t *testing.T) {
	q := NewQueue(func() int { return 2 })
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = q.Run(func() error { <-release; return nil })
		}()
	}
	waitFor(t, "2 运行 2 等待", func() bool {
		return q.Running() == 2 && q.Waiting() == 2
	})
	close(release)
	wg.Wait()
}

func TestQueueFailureDoesNotBlock(t *testing.T) {
	q := NewQueue(func() int { return 1 })
	boom := errors.New("boom")
	if err := q.Run(func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("应原样返回 fn 的错误: %v", err)
	}
	ran := false
	if err := q.Run(func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("失败后后续应照常跑: err=%v ran=%v", err, ran)
	}

	// 并发下失败也不堵队列。
	var done atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = q.Run(func() error {
				done.Add(1)
				if i%2 == 0 {
					return boom
				}
				return nil
			})
		}(i)
	}
	wg.Wait()
	if done.Load() != 6 {
		t.Fatalf("全部应跑完: %d", done.Load())
	}
}

func TestQueueLimitGrowsReleasesWaiters(t *testing.T) {
	var limit atomic.Int64
	limit.Store(1)
	q := NewQueue(func() int { return int(limit.Load()) })

	release := make(chan struct{})
	started := make(chan int, 3)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = q.Run(func() error {
				started <- i
				<-release
				return nil
			})
		}(i)
	}
	<-started // 第一个进槽
	waitFor(t, "2 个排队", func() bool { return q.Waiting() == 2 })

	// 调大上限，排队的应不等第一个结束就进来。
	limit.Store(3)
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("limit 调大后排队任务没有及时放行")
		}
	}
	if q.Running() != 3 {
		t.Fatalf("应 3 个同时运行: %d", q.Running())
	}
	close(release)
	wg.Wait()
}

func TestQueueNonPositiveLimitIsOne(t *testing.T) {
	for _, limitFn := range []func() int{func() int { return 0 }, func() int { return -5 }, nil} {
		q := NewQueue(limitFn)
		var cur, peak atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = q.Run(func() error {
					n := cur.Add(1)
					for {
						p := peak.Load()
						if n <= p || peak.CompareAndSwap(p, n) {
							break
						}
					}
					time.Sleep(10 * time.Millisecond)
					cur.Add(-1)
					return nil
				})
			}()
		}
		wg.Wait()
		if peak.Load() != 1 {
			t.Fatalf("limit<=0 或 nil 应按 1 串行，峰值: %d", peak.Load())
		}
	}
}

// limit=1 时按到达顺序执行（FIFO）。
func TestQueueFIFO(t *testing.T) {
	q := NewQueue(func() int { return 1 })
	release := make(chan struct{})
	var mu sync.Mutex
	var order []int
	var wg sync.WaitGroup
	launch := func(i int, block bool) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = q.Run(func() error {
				mu.Lock()
				order = append(order, i)
				mu.Unlock()
				if block {
					<-release
				}
				return nil
			})
		}()
	}
	launch(0, true)
	waitFor(t, "第一个运行", func() bool { return q.Running() == 1 })
	for i := 1; i <= 3; i++ {
		launch(i, false)
		waitFor(t, "排队登记", func() bool { return q.Waiting() == i })
	}
	close(release)
	wg.Wait()
	if len(order) != 4 || order[0] != 0 || order[1] != 1 || order[2] != 2 || order[3] != 3 {
		t.Fatalf("应按到达顺序执行: %v", order)
	}
}

func TestQueuePanicReleasesSlot(t *testing.T) {
	q := NewQueue(func() int { return 1 })
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic 应向上传播")
			}
		}()
		_ = q.Run(func() error { panic("x") })
	}()
	if q.Running() != 0 {
		t.Fatalf("panic 后槽位应释放: running=%d", q.Running())
	}
	if err := q.Run(func() error { return nil }); err != nil {
		t.Fatalf("panic 后队列应可用: %v", err)
	}
}
