package sshconn

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
)

// 转发类型，与 store 的常量同值。
const (
	ForwardLocal   = "local"
	ForwardRemote  = "remote"
	ForwardDynamic = "dynamic"
)

// ForwardRule 是一条端口转发规则。
type ForwardRule struct {
	Type       string
	ListenAddr string // 空为 127.0.0.1
	ListenPort int
	TargetAddr string // 动态转发不用
	TargetPort int
	Disabled   bool // 禁用不启动，状态记未启用不报错
}

// Describe 规则的人话描述，状态区与错误提示用。
func (r ForwardRule) Describe() string {
	addr := r.ListenAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	switch r.Type {
	case ForwardLocal:
		return fmt.Sprintf("本地 %s:%d → %s:%d", addr, r.ListenPort, r.TargetAddr, r.TargetPort)
	case ForwardRemote:
		return fmt.Sprintf("远程 %s:%d → %s:%d", addr, r.ListenPort, r.TargetAddr, r.TargetPort)
	case ForwardDynamic:
		return fmt.Sprintf("动态 SOCKS %s:%d", addr, r.ListenPort)
	}
	return r.Type
}

// Short 是状态区的紧凑描述：本地 8080→127.0.0.1:80。
func (r ForwardRule) Short() string {
	switch r.Type {
	case ForwardLocal:
		return fmt.Sprintf("本地 %d→%s:%d", r.ListenPort, r.TargetAddr, r.TargetPort)
	case ForwardRemote:
		return fmt.Sprintf("远程 %d→%s:%d", r.ListenPort, r.TargetAddr, r.TargetPort)
	case ForwardDynamic:
		return fmt.Sprintf("动态 SOCKS %d", r.ListenPort)
	}
	return r.Type
}

// IsLoopbackListen 监听地址是否只绑本机（空/127.0.0.1/::1/localhost）。
// 非回环意味着局域网可达，保存时要警告。
func IsLoopbackListen(addr string) bool {
	if addr == "" || addr == "localhost" {
		return true
	}
	ip := net.ParseIP(addr)
	return ip != nil && ip.IsLoopback()
}

// ForwardStatus 是一条转发的启动结果。
type ForwardStatus struct {
	Rule   ForwardRule
	Active bool
	Err    string
}

// 转发资源上限：单会话并发连接数与空闲超时，防无限 goroutine/连接。
var (
	maxForwardConns    = 128
	forwardIdleTimeout = 10 * time.Minute
)

// acquireForward 占一个转发并发槽，满了返回 false（调用方直接关连接）。
func (s *Session) acquireForward() (func(), bool) {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	if s.fwdActive >= maxForwardConns {
		return nil, false
	}
	s.fwdActive++
	return func() {
		s.fwdMu.Lock()
		s.fwdActive--
		s.fwdMu.Unlock()
	}, true
}

// ForwardStatus 返回各转发规则的启动状态。
func (s *Session) ForwardStatus() []ForwardStatus {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	return append([]ForwardStatus(nil), s.fwdStatus...)
}

// startForwards 逐条启动转发，失败只记状态，不拖垮 SSH 连接。
// deadline 是拨号总截止，远程转发启动不许越过它无限等回复。
func (s *Session) startForwards(rules []ForwardRule, deadline time.Time, stageCap time.Duration) {
	for _, r := range rules {
		st := ForwardStatus{Rule: r}
		if r.Type != ForwardLocal && r.Type != ForwardRemote && r.Type != ForwardDynamic {
			st.Err = "转发类型不对：" + r.Type
			s.fwdMu.Lock()
			s.fwdStatus = append(s.fwdStatus, st)
			s.fwdMu.Unlock()
			continue
		}
		if r.Disabled {
			s.fwdMu.Lock()
			s.fwdStatus = append(s.fwdStatus, st)
			s.fwdMu.Unlock()
			continue
		}
		ln, err := s.listenForward(r, deadline, stageCap)
		if err != nil {
			st.Err = err.Error()
		} else {
			st.Active = true
			s.fwdMu.Lock()
			s.fwdClosers = append(s.fwdClosers, forwardCloser{closer: ln, remote: r.Type == ForwardRemote})
			s.fwdMu.Unlock()
			go s.acceptForward(ln, r)
		}
		s.fwdMu.Lock()
		s.fwdStatus = append(s.fwdStatus, st)
		s.fwdMu.Unlock()
	}
}

func (s *Session) listenForward(r ForwardRule, deadline time.Time, stageCap time.Duration) (net.Listener, error) {
	addr := r.ListenAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	listen := net.JoinHostPort(addr, strconv.Itoa(r.ListenPort))
	if r.Type == ForwardRemote {
		timeout := stageCap
		if !deadline.IsZero() {
			if remain := time.Until(deadline); remain < timeout {
				timeout = remain
			}
		}
		if timeout <= 0 {
			timeout = time.Millisecond
		}
		type result struct {
			ln  net.Listener
			err error
		}
		ch := make(chan result, 1)
		go func() {
			ln, err := s.client.Listen("tcp", listen)
			ch <- result{ln, err}
		}()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case res := <-ch:
			if res.err != nil {
				return nil, fmt.Errorf("远程监听 %s 失败（服务器可能没开 AllowTcpForwarding）: %w", listen, res.err)
			}
			return res.ln, nil
		case <-timer.C:
			// 迟到的监听立即关掉，不留无人管理的远程端口。
			go func() {
				if res := <-ch; res.ln != nil {
					res.ln.Close()
				}
			}()
			return nil, fmt.Errorf("远程监听 %s 超时（服务器没回复转发请求）", listen)
		}
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, fmt.Errorf("监听 %s 失败（端口可能被占）: %w", listen, err)
	}
	return ln, nil
}

func (s *Session) acceptForward(ln net.Listener, r ForwardRule) {
	backoff := 50 * time.Millisecond
	for {
		c, err := ln.Accept()
		if err != nil {
			// 监听被关（断开/关转发）才退出；临时错误等一下重试，
			// 不静默停掉转发而界面还显示活跃。
			s.fwdMu.Lock()
			closed := s.fwdClosed
			s.fwdMu.Unlock()
			if closed {
				return
			}
			time.Sleep(backoff)
			if backoff < 5*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 50 * time.Millisecond
		release, ok := s.acquireForward()
		if !ok {
			c.Close() // 并发已满，拒绝新连接不堆 goroutine
			continue
		}
		go func() {
			defer release()
			s.handleForward(c, r)
		}()
	}
}

// trackConn 登记转发连接，转发已关返回 false 并关掉该连接：
// 调用方拨号前先登记入站、拨号后登记目标，任一 false 就放弃，
// 不让 CloseForwards 之后拨出的连接无人管理地残留。
func (s *Session) trackConn(c net.Conn) (func(), bool) {
	s.fwdMu.Lock()
	if s.fwdClosed {
		s.fwdMu.Unlock()
		c.Close()
		return func() {}, false
	}
	if s.fwdConns == nil {
		s.fwdConns = map[net.Conn]struct{}{}
	}
	s.fwdConns[c] = struct{}{}
	s.fwdMu.Unlock()
	return func() {
		s.fwdMu.Lock()
		delete(s.fwdConns, c)
		s.fwdMu.Unlock()
	}, true
}

// dialSSH 带超时经 SSH 拨目标，超时放弃等待（连接晚到自动关）。
func (s *Session) dialSSH(addr string) (net.Conn, error) {
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := s.client.Dial("tcp", addr)
		ch <- result{c, err}
	}()
	select {
	case r := <-ch:
		return r.c, r.err
	case <-time.After(10 * time.Second):
		go func() {
			if r := <-ch; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, fmt.Errorf("转发拨号超时")
	}
}

func (s *Session) handleForward(c net.Conn, r ForwardRule) {
	defer c.Close()
	untrack, ok := s.trackConn(c)
	if !ok {
		return // 转发已关，拨号前就放弃
	}
	defer untrack()
	var target net.Conn
	var err error
	switch r.Type {
	case ForwardLocal:
		target, err = s.dialSSH(net.JoinHostPort(r.TargetAddr, strconv.Itoa(r.TargetPort)))
	case ForwardRemote:
		target, err = net.DialTimeout("tcp", net.JoinHostPort(r.TargetAddr, strconv.Itoa(r.TargetPort)), 10*time.Second)
	case ForwardDynamic:
		target, err = s.socksConnect(c)
	}
	if err != nil || target == nil {
		return
	}
	defer target.Close()
	untrackTarget, ok := s.trackConn(target)
	if !ok {
		return // 拨号期间转发被关，目标连接随 defer 关掉
	}
	defer untrackTarget()
	proxyConns(c, target)
}

// proxyConns 双向转发；一方向读完只半关闭对端写端，等另一方向传完，
// 不然客户端半关闭后服务端的响应会被截断。空闲超时靠活动时间戳
// 加看门狗关两端：SSH channel 不支持 deadline，只设 deadline 对它无效。
func proxyConns(a, b net.Conn) {
	// 快照空闲超时到局部：看门狗 goroutine 只读局部值，
	// 不与全局变量的读写（测试改值/恢复）竞态。
	idleTimeout := forwardIdleTimeout
	var activity atomic.Int64
	activity.Store(time.Now().UnixNano())
	touch := func() { activity.Store(time.Now().UnixNano()) }
	done := make(chan struct{}, 2)
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		tick := idleTimeout / 4
		if tick < 10*time.Millisecond {
			tick = 10 * time.Millisecond
		}
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		for {
			select {
			case <-stopWatch:
				return
			case now := <-ticker.C:
				if now.Sub(time.Unix(0, activity.Load())) > idleTimeout {
					a.Close()
					b.Close()
					return
				}
			}
		}
	}()
	copyHalf := func(dst, src net.Conn) {
		buf := make([]byte, 32<<10)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				touch()
				if _, werr := dst.Write(buf[:n]); werr != nil {
					break
				}
				touch()
			}
			if err != nil {
				break
			}
		}
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			dst.Close()
		}
		done <- struct{}{}
	}
	go copyHalf(a, b)
	go copyHalf(b, a)
	<-done
	// 一方向已结束（半关闭），另一方向只给硬截止宽限：到点直接
	// 关两端。不能靠空闲看门狗——对端持续发数据会不断刷新
	// activity，半关闭连接就能无限占转发槽。
	grace := idleTimeout
	if grace > 30*time.Second {
		grace = 30 * time.Second
	}
	timer := time.NewTimer(grace)
	select {
	case <-done:
		timer.Stop()
	case <-timer.C:
		a.Close()
		b.Close()
		<-done
	}
	close(stopWatch)
	<-watchDone // 等看门狗退出再返回，不留游离 goroutine
}

// socksConnect 处理 SOCKS5 无认证 CONNECT，成功回成功应答并返回目标连接。
func (s *Session) socksConnect(c net.Conn) (net.Conn, error) {
	// 握手 10 秒 deadline，半截握手不长期占连接。
	c.SetDeadline(time.Now().Add(10 * time.Second))
	defer c.SetDeadline(time.Time{})
	head := make([]byte, 2)
	if _, err := io.ReadFull(c, head); err != nil {
		return nil, err
	}
	if head[0] != 5 {
		return nil, fmt.Errorf("不是 SOCKS5")
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return nil, err
	}
	if !slices.Contains(methods, 0) {
		c.Write([]byte{5, 0xff})
		return nil, fmt.Errorf("SOCKS 客户端不支持无认证")
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return nil, err
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil {
		return nil, err
	}
	if req[0] != 5 || req[1] != 1 { // 只支持 CONNECT
		c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
		return nil, fmt.Errorf("SOCKS 只支持 CONNECT")
	}
	var host string
	switch req[3] {
	case 1:
		ip := make([]byte, 4)
		if _, err := io.ReadFull(c, ip); err != nil {
			return nil, err
		}
		host = net.IP(ip).String()
	case 3:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(c, lb); err != nil {
			return nil, err
		}
		name := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(c, name); err != nil {
			return nil, err
		}
		host = string(name)
	case 4:
		ip := make([]byte, 16)
		if _, err := io.ReadFull(c, ip); err != nil {
			return nil, err
		}
		host = net.IP(ip).String()
	default:
		c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return nil, fmt.Errorf("SOCKS 地址类型不支持")
	}
	portBuf := make([]byte, 2)
	if _, err := io.ReadFull(c, portBuf); err != nil {
		return nil, err
	}
	port := binary.BigEndian.Uint16(portBuf)
	target, err := s.dialSSH(net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return nil, err
	}
	if _, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		target.Close()
		return nil, err
	}
	return target, nil
}
