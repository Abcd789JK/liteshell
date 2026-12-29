package sshconn

import (
	"net"
	"testing"
	"time"
)

// 半关闭后对端持续发数据，硬截止到点必须断开，不无限占槽。
func TestProxyConnsHalfCloseHardDeadline(t *testing.T) {
	old := forwardIdleTimeout
	forwardIdleTimeout = 200 * time.Millisecond
	defer func() { forwardIdleTimeout = old }()
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	done := make(chan struct{})
	go func() { proxyConns(a1, b1); close(done) }()
	// a 方向立即半关闭（关 a2 写端等价：关连接让 a1 读 EOF）
	a2.Close()
	// b 持续发数据刷新 activity
	stop := make(chan struct{})
	go func() {
		buf := make([]byte, 1024)
		go func() { // 读掉转发到 a 的数据，防 Pipe 阻塞
			for {
				if _, err := a1.Read(buf); err != nil {
					return
				}
			}
		}()
		for {
			select {
			case <-stop:
				return
			default:
				b2.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
				b2.Write([]byte("x"))
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("半关闭硬截止未断开")
	}
	close(stop)
	b2.Close()
}

func TestTrackConnClosedReturnsFalse(t *testing.T) {
	s := &Session{}
	c1, c2 := net.Pipe()
	defer c2.Close()
	untrack, ok := s.trackConn(c1)
	if !ok {
		t.Fatal("未关时应登记成功")
	}
	untrack()
	s.CloseForwards()
	c3, c4 := net.Pipe()
	defer c4.Close()
	if _, ok := s.trackConn(c3); ok {
		t.Fatal("转发已关应返回 false")
	}
}
