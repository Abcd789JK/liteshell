package transfers

import (
	"context"
	"sync"
	"time"
)

// limitPollInterval 有人排队时广播复查的间隔，让 limit 调大后排队的能及时进。
const limitPollInterval = 25 * time.Millisecond

// Queue 并行传输队列：同时运行数不超过 limit，按到达顺序（FIFO）放行。
type Queue struct {
	mu        sync.Mutex
	cond      *sync.Cond
	limit     func() int
	running   int
	waiting   int
	next      int64          // 下一个排队号
	admitted  int64          // 已放行数，排队号等于它的是队首
	polling   bool           // 复查广播 goroutine 是否在跑
	cancelled map[int64]bool // 排队中取消的票号，放行时跳过
}

// NewQueue 建队列；limit 每次取槽/复查时调用（设置可动态改），<=0 或 nil 按 1。
// limit 在队列锁内调用，要快且不能回调 Queue 的方法。
func NewQueue(limit func() int) *Queue {
	q := &Queue{limit: limit}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *Queue) effectiveLimit() (n int) {
	n = 1
	defer func() { _ = recover() }()
	if q.limit == nil {
		return 1
	}
	if v := q.limit(); v > 0 {
		n = v
		return n
	}
	return 1
}

// Run 阻塞等槽，运行 fn 后释放槽，返回 fn 的错误；失败/panic 都不堵后续（panic 继续向上传）。
func (q *Queue) Run(fn func() error) error {
	return q.RunContext(context.Background(), fn)
}

// RunContext 同 Run，排队等待时 ctx 取消直接退出不运行 fn。
func (q *Queue) RunContext(ctx context.Context, fn func() error) error {
	if fn == nil {
		return nil
	}
	q.mu.Lock()
	ticket := q.next
	q.next++
	q.waiting++
	for {
		for q.cancelled[q.admitted] {
			delete(q.cancelled, q.admitted)
			q.admitted++
		}
		if ticket == q.admitted && q.running < q.effectiveLimit() {
			break
		}
		if ctx.Err() != nil {
			q.waiting--
			if q.cancelled == nil {
				q.cancelled = map[int64]bool{}
			}
			q.cancelled[ticket] = true
			q.cond.Broadcast()
			q.mu.Unlock()
			return ctx.Err()
		}
		q.startPollerLocked()
		q.cond.Wait()
	}
	if err := ctx.Err(); err != nil {
		q.waiting--
		q.admitted++
		q.cond.Broadcast()
		q.mu.Unlock()
		return err
	}
	q.waiting--
	q.admitted++
	q.running++
	q.cond.Broadcast() // 队首换人，有空槽时下一个立刻复查
	q.mu.Unlock()
	if err := ctx.Err(); err != nil {
		q.mu.Lock()
		q.running--
		q.cond.Broadcast()
		q.mu.Unlock()
		return err
	}

	defer func() {
		q.mu.Lock()
		q.running--
		q.cond.Broadcast()
		q.mu.Unlock()
	}()
	return fn()
}

// Running 当前运行数。
func (q *Queue) Running() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.running
}

// Waiting 当前排队数。
func (q *Queue) Waiting() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiting
}

// startPollerLocked 有人排队期间定时广播复查，limit 调大不用等槽位释放；没人排队自动停。
func (q *Queue) startPollerLocked() {
	if q.polling {
		return
	}
	q.polling = true
	go func() {
		ticker := time.NewTicker(limitPollInterval)
		defer ticker.Stop()
		for range ticker.C {
			q.mu.Lock()
			if q.waiting == 0 {
				q.polling = false
				q.mu.Unlock()
				return
			}
			q.cond.Broadcast()
			q.mu.Unlock()
		}
	}()
}
