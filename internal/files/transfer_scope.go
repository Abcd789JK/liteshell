package files

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// transferScope 一次传输的独占 SFTP 通道与取消/停滞看门狗。
// 传输不共用标签的文件面板客户端：取消或停滞时关独占通道，
// 真正打断阻塞中的 SFTP 请求，又不误伤文件列表和其他传输。
type transferScope struct {
	ctx       context.Context
	parent    *Client
	client    *Client
	exclusive bool
	lockID    string

	stall         time.Duration
	done          chan struct{}
	watchDone     chan struct{}
	closeOnce     sync.Once
	interruptOnce sync.Once
	stalled       atomic.Bool
	activity      atomic.Int64
	stallPaused   atomic.Int32

	mu           sync.Mutex
	localClosers map[io.Closer]struct{}
}

func (c *Client) beginTransfer(ctx context.Context) (*transferScope, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lockID := c.identity
	if lockID == "" {
		lockID = fmt.Sprintf("%p", c.c)
	}
	s := &transferScope{
		ctx:          ctx,
		parent:       c,
		client:       c,
		lockID:       lockID,
		stall:        stallTimeout,
		done:         make(chan struct{}),
		watchDone:    make(chan struct{}),
		localClosers: map[io.Closer]struct{}{},
	}
	s.touch()
	if c.conn == nil {
		// Wrap 的测试客户端没有 SSH 连接可再开通道，只能共用；
		// 生产路径经 New/NewTimeout 都有 conn，走独占通道。
		go s.watch()
		return s, nil
	}
	type result struct {
		client *Client
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		fc, err := newClientTimeout(c.conn, 30*time.Second, false)
		ch <- result{fc, err}
	}()
	select {
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.client != nil {
				r.client.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		r.client.identity = c.identity
		s.client = r.client
		s.exclusive = true
	}
	go s.watch()
	return s, nil
}

func (s *transferScope) touch() {
	s.activity.Store(time.Now().UnixNano())
}

// check 阶段间查取消/停滞，返回可直接上抛的错误。
func (s *transferScope) check() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.stalled.Load() {
		return s.stallErr()
	}
	return nil
}

func (s *transferScope) stallErr() error {
	return fmt.Errorf("传输停滞超过 %s，已中止并保留已传部分，请重试", s.stall)
}

// mapErr 把通道被关引发的底层错误映射回取消/停滞原因。
func (s *transferScope) mapErr(err error) error {
	if err == nil {
		return nil
	}
	if cerr := s.ctx.Err(); cerr != nil {
		return cerr
	}
	if s.stalled.Load() {
		return s.stallErr()
	}
	return err
}

func (s *transferScope) watch() {
	defer close(s.watchDone)
	tick := s.stall / 4
	if tick < 10*time.Millisecond {
		tick = 10 * time.Millisecond
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			s.interrupt()
			return
		case <-s.done:
			return
		case now := <-ticker.C:
			if s.stallPaused.Load() > 0 {
				s.touch()
				continue
			}
			if now.Sub(time.Unix(0, s.activity.Load())) > s.stall {
				s.stalled.Store(true)
				s.interrupt()
				return
			}
		}
	}
}

// interrupt 关独占通道和本地句柄，打断阻塞读写；只执行一次。
func (s *transferScope) interrupt() {
	s.interruptOnce.Do(func() {
		s.mu.Lock()
		closers := make([]io.Closer, 0, len(s.localClosers))
		for c := range s.localClosers {
			closers = append(closers, c)
		}
		s.mu.Unlock()
		for _, c := range closers {
			c.Close()
		}
		if s.exclusive {
			go s.client.Close()
		}
	})
}

// addLocalCloser 登记本地文件句柄，取消时关它打断本地阻塞读。
func (s *transferScope) addLocalCloser(c io.Closer) func() {
	s.mu.Lock()
	s.localClosers[c] = struct{}{}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.localClosers, c)
		s.mu.Unlock()
	}
}

// lockPart 等 .part 锁期间暂停停滞判定，排队不算假死。
func (s *transferScope) lockPart(key string) (func(), error) {
	s.stallPaused.Add(1)
	release, err := lockPartTarget(s.ctx, key)
	s.stallPaused.Add(-1)
	s.touch()
	return release, err
}

func (s *transferScope) close() {
	s.closeOnce.Do(func() {
		close(s.done)
		<-s.watchDone
		if s.exclusive {
			// 异步关：服务器不回通道关闭时不堵传输返回。
			go s.client.Close()
		}
	})
}
