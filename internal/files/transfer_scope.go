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

// remoteLockPath 解析远程路径的真实路径（含末级链接链），别名
// 路径算同一把锁；锁键一律小写：远程可能是大小写不敏感文件
// 系统（Windows/macOS 服务器），A 与 a 是同一文件必须同锁，
// 大小写敏感服务器上只是多串行、不会写坏。解析失败（父目录
// 还不存在等）退回已解析前缀加剩余段，不挡传输本身；链接环
// 用环上字典序最小的链接路径作键，环上任一别名进来都同锁。
func (s *transferScope) remoteLockPath(remote string) string {
	resolved, links, err := s.resolveRemote(remote, false)
	s.touch()
	if err != nil {
		resolved = path.Clean(remote)
		for _, l := range links {
			if l < resolved {
				resolved = l
			}
		}
	}
	return strings.ToLower(resolved)
}

// resolveRemote 逐段解析远程路径符号链接（含末级，链接指向链接
// 一路跟到底，相对目标按链接所在目录拼，.. 逐段退）。
// strict 为真时任一段 Lstat/ReadLink 失败或链接环都返回错误
// （快速删除 fail-closed 用）；为假时查不到的尾段原样拼回
// （上传目标父目录可能还没建），只有链接环返回错误并带回
// 途经的链接路径供锁键归一。
func (s *transferScope) resolveRemote(p string, strict bool) (string, []string, error) {
	clean := path.Clean(p)
	if !path.IsAbs(clean) {
		if strict {
			return "", nil, fmt.Errorf("远程路径不是绝对路径：%s", p)
		}
		clean = "/" + clean
	}
	queue := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	resolved := "/"
	var links []string
	for len(queue) > 0 {
		part := queue[0]
		queue = queue[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			resolved = Parent(resolved)
			continue
		}
		candidate := path.Join(resolved, part)
		info, err := s.client.c.Lstat(candidate)
		if err != nil {
			if strict {
				return "", links, fmt.Errorf("解析 %s 失败：%w", candidate, err)
			}
			return path.Join(append([]string{candidate}, queue...)...), links, nil
		}
		if info.Mode()&os.ModeSymlink == 0 {
			resolved = candidate
			continue
		}
		links = append(links, candidate)
		if len(links) > 40 {
			return "", links, fmt.Errorf("符号链接环或链太深：%s", p)
		}
		target, err := s.client.c.ReadLink(candidate)
		if err != nil {
			if strict {
				return "", links, fmt.Errorf("读符号链接 %s 失败：%w", candidate, err)
			}
			return path.Join(append([]string{candidate}, queue...)...), links, nil
		}
		if path.IsAbs(target) {
			resolved = "/"
		}
		queue = append(strings.Split(target, "/"), queue...)
	}
	return resolved, links, nil
}

// ResolveRemotePathErr 逐级解析远程路径符号链接（含末级链），
// 解析失败返回错误，绝不退回原路径：快速删除拿它查保护目录，
// 查不清就必须停（fail-closed），退回原路径会让中间链接把
// rm -rf 带进系统目录。注意解析与执行之间仍有 TOCTOU 窗口
// （链接可被换），SFTP/SSH exec 无 openat2 式原子手段，只能
// 把窗口压到执行前一刻，见调用方。
func (c *Client) ResolveRemotePathErr(p string) (string, error) {
	if c.c == nil {
		return "", fmt.Errorf("SFTP 未连接，无法解析 %s", p)
	}
	s := &transferScope{client: c}
	resolved, _, err := s.resolveRemote(p, true)
	return resolved, err
}

// ResolveRemotePath 同 ResolveRemotePathErr，但保留旧签名给现有
// 调用方：解析失败返回 "/"——IsProtectedPath("/") 为真，快速
// 删除会被挡下（fail-closed），而不是拿原路径继续删。新调用方
// 请用 ResolveRemotePathErr 区分失败原因。
func (c *Client) ResolveRemotePath(p string) string {
	resolved, err := c.ResolveRemotePathErr(p)
	if err != nil {
		return "/"
	}
	return resolved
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
