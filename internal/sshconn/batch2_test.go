package sshconn

import (
	"net"
	"testing"
	"time"
)

// S11: proxyConns 空闲超时断开。
func TestProxyConnsIdleTimeout(t *testing.T) {
	old := forwardIdleTimeout
	forwardIdleTimeout = 100 * time.Millisecond
	defer func() { forwardIdleTimeout = old }()
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	defer a2.Close()
	defer b2.Close()
	done := make(chan struct{})
	go func() { proxyConns(a1, b1); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("空闲转发未超时断开")
	}
}

// S11: 并发上限信号量满时拒绝新连接。
func TestForwardSemaphoreLimit(t *testing.T) {
	s := &Session{}
	old := maxForwardConns
	maxForwardConns = 1
	defer func() { maxForwardConns = old }()
	release, ok := s.acquireForward()
	if !ok {
		t.Fatal("第一条应放行")
	}
	if _, ok := s.acquireForward(); ok {
		t.Fatal("超上限应拒绝")
	}
	release()
	if _, ok := s.acquireForward(); !ok {
		t.Fatal("释放后应放行")
	}
}

type noDeadlineConn struct{ net.Conn }

func (noDeadlineConn) SetDeadline(time.Time) error      { return net.ErrClosed }
func (noDeadlineConn) SetReadDeadline(time.Time) error  { return net.ErrClosed }
func (noDeadlineConn) SetWriteDeadline(time.Time) error { return net.ErrClosed }

// SSH channel 不支持 deadline，空闲超时也要靠看门狗断开。
func TestProxyConnsIdleTimeoutNoDeadline(t *testing.T) {
	old := forwardIdleTimeout
	forwardIdleTimeout = 100 * time.Millisecond
	defer func() { forwardIdleTimeout = old }()
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	defer a2.Close()
	defer b2.Close()
	done := make(chan struct{})
	go func() { proxyConns(noDeadlineConn{a1}, noDeadlineConn{b1}); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("不支持 deadline 的连接空闲未超时断开")
	}
}
