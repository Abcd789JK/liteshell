package sshconn

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// 远程转发请求永不回复时，Dial 不能无限挂：转发记失败，会话照常可用。
func TestRemoteForwardStartTimeout(t *testing.T) {
	srv := startFakeSSH(t)
	srv.forwardHang = true
	cfg := baseCfg(srv.port())
	cfg.Timeout = 300 * time.Millisecond
	cfg.Forwards = []ForwardRule{{Type: ForwardRemote, ListenAddr: "127.0.0.1", ListenPort: freePort(t), TargetAddr: "127.0.0.1", TargetPort: 80}}
	type result struct {
		sess *Session
		err  error
	}
	done := make(chan result, 1)
	go func() {
		sess, err := Dial(cfg)
		done <- result{sess, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("转发超时不应拖垮连接：%v", r.err)
		}
		defer r.sess.Close()
		st := r.sess.ForwardStatus()
		if len(st) != 1 || st[0].Active || !strings.Contains(st[0].Err, "超时") {
			t.Fatalf("转发应记超时失败：%+v", st)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("远程转发启动无超时，Dial 挂住了")
	}
}

// 半死连接不回复 cancel-tcpip-forward 时，CloseForwards 与 Close 都不能挂。
func TestCloseRemoteForwardCancelHang(t *testing.T) {
	srv := startFakeSSH(t)
	srv.cancelHang = true
	cfg := baseCfg(srv.port())
	cfg.Forwards = []ForwardRule{{Type: ForwardRemote, ListenAddr: "127.0.0.1", ListenPort: freePort(t), TargetAddr: "127.0.0.1", TargetPort: 80}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		sess.CloseForwards()
		sess.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel-tcpip-forward 不回复时关闭挂住了")
	}
}

// 远程转发超时后迟到成功：监听要被关掉，不留无人管理的远程端口。
func TestRemoteForwardLateSuccessClosed(t *testing.T) {
	srv := startFakeSSH(t)
	srv.forwardDelay = 700 * time.Millisecond
	cfg := baseCfg(srv.port())
	cfg.Timeout = 300 * time.Millisecond
	rp := freePort(t)
	cfg.Forwards = []ForwardRule{{Type: ForwardRemote, ListenAddr: "127.0.0.1", ListenPort: rp, TargetAddr: "127.0.0.1", TargetPort: 80}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if st := sess.ForwardStatus(); len(st) != 1 || st[0].Active {
		t.Fatalf("超时转发不应活跃：%+v", st)
	}
	time.Sleep(900 * time.Millisecond)
	// 迟到监听被关后，端口应能重新绑定。
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", rp))
	if err != nil {
		t.Fatalf("迟到远程监听没关，端口仍被占：%v", err)
	}
	ln.Close()
}

// keepalive 失败触发关闭时，远程转发 cancel 不回复也不能堵住。
func TestKeepaliveCloseWithRemoteForwardCancelHang(t *testing.T) {
	srv := startFakeSSH(t)
	srv.cancelHang = true
	cfg := baseCfg(srv.port())
	cfg.Keepalive = 50 * time.Millisecond
	cfg.Forwards = []ForwardRule{{Type: ForwardRemote, ListenAddr: "127.0.0.1", ListenPort: freePort(t), TargetAddr: "127.0.0.1", TargetPort: 80}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// fake 服务对 keepalive 回复 false，保活失败应关连接。
	time.Sleep(300 * time.Millisecond)
	deadline := time.Now().Add(3 * time.Second)
	for {
		done := make(chan struct{})
		go func() {
			sess.Close()
			close(done)
		}()
		select {
		case <-done:
			return
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("keepalive 关闭被远程转发 cancel 堵住")
		}
	}
}
