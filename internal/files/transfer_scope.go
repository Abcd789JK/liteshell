package files

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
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
	owner     uint64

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

var transferOwnerSeq atomic.Uint64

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
		owner:        transferOwnerSeq.Add(1),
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

// remoteLockPath 解析远程父目录的真实路径，别名路径算同一把锁。
// 解析失败（父目录不存在等）退回规范路径，不挡传输本身。
func (s *transferScope) remoteLockPath(remote string) string {
	clean := path.Clean(remote)
	// 目标本身是链接时解析到真实文件，别名与真名同一把锁。
	if li, err := s.client.c.Lstat(clean); err == nil && li.Mode()&os.ModeSymlink != 0 {
		if target, err := s.client.c.ReadLink(clean); err == nil {
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(clean), target)
			}
			clean = path.Clean(target)
		}
	}
	real := s.resolveRemoteDir(path.Dir(clean))
	s.touch()
	if real == "" {
		return clean
	}
	return path.Join(real, path.Base(clean))
}

// resolveRemoteDir 逐级解析父目录符号链接（部分 SFTP 服务的
// RealPath 不解析链接），失败退回原路径。
func (s *transferScope) resolveRemoteDir(dir string) string {
	cur := path.Clean(dir)
	for range 40 {
		parts := strings.Split(strings.TrimPrefix(cur, "/"), "/")
		resolved := "/"
		changed := false
		for i, part := range parts {
			if part == "" || part == "." {
				continue
			}
			candidate := path.Join(resolved, part)
			info, err := s.client.c.Lstat(candidate)
			if err != nil {
				return cur
			}
			if info.Mode()&os.ModeSymlink == 0 {
				resolved = candidate
				continue
			}
			target, err := s.client.c.ReadLink(candidate)
			if err != nil {
				return cur
			}
			if !path.IsAbs(target) {
				target = path.Join(resolved, target)
			}
			rest := strings.Join(parts[i+1:], "/")
			cur = path.Clean(path.Join(target, rest))
			changed = true
			break
		}
		if !changed {
			return resolved
		}
	}
	return cur
}

// ResolveRemotePath 逐级解析远程路径符号链接（含末级），失败退回原路径。
func (c *Client) ResolveRemotePath(p string) string {
	s := &transferScope{client: c}
	clean := path.Clean(p)
	if li, err := c.c.Lstat(clean); err == nil && li.Mode()&os.ModeSymlink != 0 {
		if target, err := c.c.ReadLink(clean); err == nil {
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(clean), target)
			}
			clean = path.Clean(target)
		}
	}
	real := s.resolveRemoteDir(path.Dir(clean))
	if real == "" {
		return clean
	}
	return path.Join(real, path.Base(clean))
}

// localLockPath 解析本地父目录的真实路径，别名路径算同一把锁。
func localLockPath(local string) string {
	clean := filepath.Clean(local)
	real, err := filepath.EvalSymlinks(filepath.Dir(clean))
	if err != nil {
		return downLockPath(clean)
	}
	return downLockPath(filepath.Join(real, filepath.Base(clean)))
}

// lockFile 锁目标及 .part/.meta，等锁期间暂停停滞判定。
func (s *transferScope) lockFile(ns, target string) (func(), error) {
	return s.lockPaths(ns, []string{target, target + ".part", target + ".part.meta"})
}

// lockTree 锁整棵目录目标，与嵌套单文件互斥。
func (s *transferScope) lockTree(ns, root string) (func(), error) {
	return s.lockPaths(ns, []string{root})
}

func (s *transferScope) lockPaths(ns string, paths []string) (func(), error) {
	s.stallPaused.Add(1)
	release, err := lockPaths(s.ctx, s.owner, ns, paths)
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
