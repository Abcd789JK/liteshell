package sshconn

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigTimeout(t *testing.T) {
	if got := (Config{}).timeout(); got != 15*time.Second {
		t.Errorf("未设超时应 15s，实际 %v", got)
	}
	if got := (Config{Timeout: -time.Second}).timeout(); got != 15*time.Second {
		t.Errorf("负超时应 15s，实际 %v", got)
	}
	if got := (Config{Timeout: 3 * time.Second}).timeout(); got != 3*time.Second {
		t.Errorf("自定义超时 = %v", got)
	}
}

func TestKeepaliveLoopStopsOnDone(t *testing.T) {
	done := make(chan struct{})
	sent := make(chan struct{}, 16)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		keepaliveLoop(done, time.Millisecond, func() error {
			sent <- struct{}{}
			return nil
		}, nil)
	}()
	for range 2 { // 至少发过两次
		select {
		case <-sent:
		case <-time.After(2 * time.Second):
			t.Fatal("保活没按间隔发送")
		}
	}
	close(done)
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("done 关闭后保活 goroutine 没退出")
	}
}

func TestKeepaliveLoopStopsOnError(t *testing.T) {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		keepaliveLoop(make(chan struct{}), time.Millisecond, func() error {
			return errors.New("连接已断")
		}, nil)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("发送失败后保活 goroutine 没退出")
	}
}

func TestSessionCloseIdempotent(t *testing.T) {
	s := &Session{done: make(chan struct{})}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil { // 重复 Close 不能 panic（done 只关一次）
		t.Fatal(err)
	}
	select {
	case <-s.done:
	default:
		t.Error("Close 应关闭 done 停保活")
	}
	empty := &Session{} // 没开保活、没连上就关
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
}

// 服务器接受 TCP 后不发 banner，握手应按 Timeout 返回，不能无限挂住。
func TestDialHandshakeTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // 收下连接但什么都不发
		}
	}()
	cfg := Config{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port,
		User: "root", Password: "pw", Timeout: 300 * time.Millisecond}
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := Dial(cfg)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "握手") {
			t.Fatalf("应报握手超时，实际 %v", err)
		}
		if time.Since(start) > 3*time.Second {
			t.Fatalf("超时返回太慢：%v", time.Since(start))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("握手无超时，Dial 挂住了")
	}
}

// 保活请求挂住不回，看门狗应触发 onFail 关连接。
func TestKeepaliveWatchdogOnHang(t *testing.T) {
	failed := make(chan struct{}, 1)
	go keepaliveLoop(make(chan struct{}), 10*time.Millisecond,
		func() error { select {} }, // 永远不回
		func() { failed <- struct{}{} })
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("保活挂住后看门狗没触发")
	}
}

// 保活报错应触发 onFail，而不是只停 goroutine。
func TestKeepaliveWatchdogOnError(t *testing.T) {
	failed := make(chan struct{}, 1)
	go keepaliveLoop(make(chan struct{}), time.Millisecond,
		func() error { return errors.New("连接已断") },
		func() { failed <- struct{}{} })
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("保活报错后 onFail 没触发")
	}
}

// 一端半关闭后，另一方向的数据不能被截断。
func TestProxyConnsHalfClose(t *testing.T) {
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	client, err := net.Dial("tcp", ln1.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	proxySide, err := ln1.Accept()
	if err != nil {
		t.Fatal(err)
	}
	targetSide, err := net.Dial("tcp", ln2.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err := ln2.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go proxyConns(proxySide, targetSide)
	// 客户端发完请求就半关闭写端，仍等完整响应。
	if _, err := client.Write([]byte("req")); err != nil {
		t.Fatal(err)
	}
	client.(*net.TCPConn).CloseWrite()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	req, err := io.ReadAll(server)
	if err != nil || string(req) != "req" {
		t.Fatalf("服务端收到 %q %v", req, err)
	}
	if _, err := server.Write([]byte("full-response")); err != nil {
		t.Fatal(err)
	}
	server.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	resp, err := io.ReadAll(client)
	if err != nil || string(resp) != "full-response" {
		t.Fatalf("半关闭后响应被截断：%q %v", resp, err)
	}
}

// stdout/stderr 两个流并发写同一缓冲：内容不丢不坏，race 干净。
func TestLimitedBufferConcurrentWrite(t *testing.T) {
	var buf limitedBuffer
	chunkA := bytes.Repeat([]byte("a"), 1024)
	chunkB := bytes.Repeat([]byte("b"), 1024)
	var wg sync.WaitGroup
	for _, chunk := range [][]byte{chunkA, chunkB} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				if _, err := buf.Write(chunk); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if buf.truncated {
		t.Fatal("未超上限不应标记截断")
	}
	if len(buf.buf) != 2*200*1024 {
		t.Fatalf("并发写入后长度 %d，想要 %d", len(buf.buf), 2*200*1024)
	}
	if n := bytes.Count(buf.buf, []byte("a")); n != 200*1024 {
		t.Fatalf("a 的数量 %d，想要 %d", n, 200*1024)
	}
	if n := bytes.Count(buf.buf, []byte("b")); n != 200*1024 {
		t.Fatalf("b 的数量 %d，想要 %d", n, 200*1024)
	}
}

// 客户端没提供无认证方法时回复 05 FF 并终止，不硬选无认证。
func TestSocksConnectRejectsNoNoAuthMethod(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	errCh := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer c.Close()
		_, err = (&Session{}).socksConnect(c)
		errCh <- err
	}()
	c, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	// 只提供用户名密码认证（0x02），不提供无认证（0x00）。
	if _, err := c.Write([]byte{5, 1, 2}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatal(err)
	}
	if reply[0] != 5 || reply[1] != 0xff {
		t.Fatalf("协商回复 %v，想要 [5 255]", reply)
	}
	if err := <-errCh; err == nil {
		t.Fatal("协商失败应返回错误")
	}
}

// C11：NewSession 卡住（执行体迟迟不登记通道）时超时先返回，
// 迟到登记被拒，执行体自行关通道不跑命令。
func TestRunCmdCoreTimeoutCoversNewSession(t *testing.T) {
	release := make(chan struct{})
	regResult := make(chan bool, 1)
	start := time.Now()
	_, err := runCmdCore(context.Background(), 50*time.Millisecond,
		func(reg func(io.Closer) bool) (string, error) {
			<-release // 模拟 NewSession 卡住
			regResult <- reg(io.NopCloser(strings.NewReader("")))
			return "ran", nil
		})
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("应超时返回，got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("超时返回太慢")
	}
	close(release)
	if ok := <-regResult; ok {
		t.Fatal("超时后迟到登记应被拒")
	}
}

// C11：ctx 取消关掉已登记的通道。
func TestRunCmdCoreCancelClosesChannel(t *testing.T) {
	closed := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := runCmdCore(ctx, 0, func(reg func(io.Closer) bool) (string, error) {
			if !reg(closeFunc(func() error { close(closed); return nil })) {
				return "", errors.New("登记被拒")
			}
			<-closed // 通道被关后命令才结束
			return "", errors.New("通道已关")
		})
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应回 context.Canceled，got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("取消后仍阻塞")
	}
}

type closeFunc func() error

func (f closeFunc) Close() error { return f() }
