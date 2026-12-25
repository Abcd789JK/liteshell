package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeSSH 是内存假 SSH 服务：密码登录、shell 通道、direct-tcpip 转发、
// tcpip-forward 远程转发。directCount 记录经它拨出的连接数。
type fakeSSH struct {
	addr         string
	directCount  atomic.Int32
	pwAttempts   atomic.Int32
	kiAttempts   atomic.Int32
	shellHang    bool
	forwardHang  bool          // tcpip-forward 永不回复
	forwardDelay time.Duration // tcpip-forward 延迟回复
	cancelHang   bool          // cancel-tcpip-forward 永不回复
	ln           net.Listener
	fwdMu        sync.Mutex
	fwdLn        map[uint32]net.Listener
}

func startFakeSSH(t *testing.T) *fakeSSH { return startFakeSSHAuth(t, false) }

// startFakeSSHAuth 同 startFakeSSH，ki 为真时同时提供 keyboard-interactive。
func startFakeSSHAuth(t *testing.T, ki bool, shellHang ...bool) *fakeSSH {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{shellHang: len(shellHang) > 0 && shellHang[0], fwdLn: map[uint32]net.Listener{}}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			f.pwAttempts.Add(1)
			if string(pw) == "pw" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	if ki {
		cfg.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := client("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			f.kiAttempts.Add(1)
			if len(answers) == 1 && answers[0] == "pw" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		}
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.addr, f.ln = ln.Addr().String(), ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c, cfg)
		}
	}()
	return f
}

func (f *fakeSSH) port() int {
	return f.ln.Addr().(*net.TCPAddr).Port
}

type directTCPIP struct {
	Host       string
	Port       uint32
	OriginHost string
	OriginPort uint32
}

type tcpipForward struct {
	BindAddr string
	BindPort uint32
}

type forwardedTCPIP struct {
	BindAddr   string
	BindPort   uint32
	OriginAddr string
	OriginPort uint32
}

func (f *fakeSSH) handle(c net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go func() {
		for req := range reqs {
			if f.forwardHang && req.Type == "tcpip-forward" {
				continue // 不回复，模拟服务器假死
			}
			if f.cancelHang && req.Type == "cancel-tcpip-forward" {
				continue // 不回复，模拟半死连接
			}
			if req.Type == "cancel-tcpip-forward" {
				var p tcpipForward
				if err := ssh.Unmarshal(req.Payload, &p); err == nil {
					f.fwdMu.Lock()
					if ln := f.fwdLn[p.BindPort]; ln != nil {
						ln.Close()
						delete(f.fwdLn, p.BindPort)
					}
					f.fwdMu.Unlock()
				}
				req.Reply(true, nil)
				continue
			}
			if req.Type == "tcpip-forward" {
				if f.forwardDelay > 0 {
					time.Sleep(f.forwardDelay)
				}
				var p tcpipForward
				if err := ssh.Unmarshal(req.Payload, &p); err != nil {
					req.Reply(false, nil)
					continue
				}
				ln, err := net.Listen("tcp", net.JoinHostPort(p.BindAddr, fmt.Sprint(p.BindPort)))
				if err != nil {
					req.Reply(false, nil)
					continue
				}
				port := uint32(ln.Addr().(*net.TCPAddr).Port)
				f.fwdMu.Lock()
				f.fwdLn[port] = ln
				f.fwdMu.Unlock()
				req.Reply(true, ssh.Marshal(struct{ Port uint32 }{port}))
				go func() {
					for {
						nc, err := ln.Accept()
						if err != nil {
							return
						}
						payload := ssh.Marshal(forwardedTCPIP{
							BindAddr: p.BindAddr, BindPort: port,
							OriginAddr: "127.0.0.1", OriginPort: 12345,
						})
						ch, chReqs, err := sconn.OpenChannel("forwarded-tcpip", payload)
						if err != nil {
							nc.Close()
							continue
						}
						go ssh.DiscardRequests(chReqs)
						go proxy(nc, ch)
					}
				}()
				continue
			}
			req.Reply(false, nil)
		}
	}()
	for ch := range chans {
		switch ch.ChannelType() {
		case "session":
			channel, reqs, err := ch.Accept()
			if err != nil {
				continue
			}
			go func() {
				for req := range reqs {
					if f.shellHang && req.Type == "shell" {
						continue // 不回 shell 请求，模拟开 shell 挂住
					}
					req.Reply(req.Type == "pty-req" || req.Type == "shell", nil)
				}
			}()
			go io.Copy(io.Discard, channel)
		case "direct-tcpip":
			var p directTCPIP
			if err := ssh.Unmarshal(ch.ExtraData(), &p); err != nil {
				ch.Reject(ssh.ConnectionFailed, "bad payload")
				continue
			}
			target, err := net.Dial("tcp", net.JoinHostPort(p.Host, fmt.Sprint(p.Port)))
			if err != nil {
				ch.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			f.directCount.Add(1)
			channel, reqs, err := ch.Accept()
			if err != nil {
				target.Close()
				continue
			}
			go ssh.DiscardRequests(reqs)
			go proxy(target, channel)
		default:
			ch.Reject(ssh.UnknownChannelType, "no")
		}
	}
}

func proxy(a, b io.ReadWriteCloser) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(a, b); done <- struct{}{} }()
	go func() { io.Copy(b, a); done <- struct{}{} }()
	<-done
	a.Close()
	b.Close()
}

func echoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(c, c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func baseCfg(port int) Config {
	return Config{Host: "127.0.0.1", Port: port, User: "root", Password: "pw", Timeout: 5 * time.Second, VerifyHostKey: func(string, string) error { return nil }}
}

func TestDialViaJump(t *testing.T) {
	jump := startFakeSSH(t)
	target := startFakeSSH(t)
	cfg := baseCfg(target.port())
	j := baseCfg(jump.port())
	j.Name = "跳板甲"
	cfg.Jump = &j
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if jump.directCount.Load() != 1 {
		t.Errorf("应经跳板拨一次目标，实际 %d", jump.directCount.Load())
	}
}

func TestDialJumpFailureDistinguished(t *testing.T) {
	target := startFakeSSH(t)
	cfg := baseCfg(target.port())
	j := baseCfg(freePort(t)) // 没人监听
	j.Name = "跳板甲"
	cfg.Jump = &j
	_, err := Dial(cfg)
	if err == nil || !strings.Contains(err.Error(), "跳板") {
		t.Errorf("跳板失败错误应点明跳板，实际 %v", err)
	}
}

func TestLocalForward(t *testing.T) {
	srv := startFakeSSH(t)
	echo := echoServer(t)
	cfg := baseCfg(srv.port())
	lp := freePort(t)
	cfg.Forwards = []ForwardRule{{Type: ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: lp, TargetAddr: "127.0.0.1", TargetPort: echo}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	st := sess.ForwardStatus()
	if len(st) != 1 || !st[0].Active || st[0].Err != "" {
		t.Fatalf("转发状态不对：%+v", st)
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", lp), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(c, "hello")
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello" {
		t.Errorf("本地转发回声失败：%q %v", buf, err)
	}
}

func TestDynamicSOCKSForward(t *testing.T) {
	srv := startFakeSSH(t)
	echo := echoServer(t)
	cfg := baseCfg(srv.port())
	lp := freePort(t)
	cfg.Forwards = []ForwardRule{{Type: ForwardDynamic, ListenAddr: "127.0.0.1", ListenPort: lp}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", lp), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	// SOCKS5 无认证握手 + CONNECT 127.0.0.1:echo
	c.Write([]byte{5, 1, 0})
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil || reply[0] != 5 || reply[1] != 0 {
		t.Fatalf("SOCKS 握手失败：%v %v", reply, err)
	}
	req := []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(echo >> 8), byte(echo)}
	c.Write(req)
	head := make([]byte, 10)
	if _, err := io.ReadFull(c, head); err != nil || head[1] != 0 {
		t.Fatalf("SOCKS CONNECT 失败：%v %v", head, err)
	}
	fmt.Fprint(c, "ping")
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Errorf("SOCKS 回声失败：%q %v", buf, err)
	}
	_ = binary.BigEndian
}

func TestRemoteForward(t *testing.T) {
	srv := startFakeSSH(t)
	echo := echoServer(t)
	cfg := baseCfg(srv.port())
	rp := freePort(t)
	cfg.Forwards = []ForwardRule{{Type: ForwardRemote, ListenAddr: "127.0.0.1", ListenPort: rp, TargetAddr: "127.0.0.1", TargetPort: echo}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	st := sess.ForwardStatus()
	if len(st) != 1 || !st[0].Active {
		t.Fatalf("远程转发状态不对：%+v", st)
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rp), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprint(c, "remote")
	buf := make([]byte, 6)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "remote" {
		t.Errorf("远程转发回声失败：%q %v", buf, err)
	}
}

func TestForwardPortOccupiedDoesNotKillSession(t *testing.T) {
	srv := startFakeSSH(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := baseCfg(srv.port())
	cfg.Forwards = []ForwardRule{{Type: ForwardLocal, ListenAddr: "127.0.0.1",
		ListenPort: ln.Addr().(*net.TCPAddr).Port, TargetAddr: "127.0.0.1", TargetPort: 80}}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatalf("转发端口被占不应拖垮连接：%v", err)
	}
	defer sess.Close()
	st := sess.ForwardStatus()
	if len(st) != 1 || st[0].Active || st[0].Err == "" {
		t.Errorf("占用状态应记录失败：%+v", st)
	}
}

// 重连场景：旧会话没关，先关它的转发，新会话同端口转发应能起来。
func TestCloseForwardsAllowsRedialSamePort(t *testing.T) {
	srv := startFakeSSH(t)
	echo := echoServer(t)
	cfg := baseCfg(srv.port())
	lp := freePort(t)
	cfg.Forwards = []ForwardRule{{Type: ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: lp, TargetAddr: "127.0.0.1", TargetPort: echo}}
	old, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	old.CloseForwards()
	old.CloseForwards() // 重复关安全
	if st := old.ForwardStatus(); len(st) != 1 || st[0].Active {
		t.Fatalf("关后状态应不活跃：%+v", st)
	}
	// 旧会话本体还没关（自然断线后重连就是这个状态）。
	next, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if st := next.ForwardStatus(); len(st) != 1 || !st[0].Active {
		t.Fatalf("重连后转发应活跃：%+v", st)
	}
}

// 密码错时只试一次，不能 password 与 keyboard-interactive 各试一遍。
func TestPasswordNotTriedTwice(t *testing.T) {
	srv := startFakeSSHAuth(t, true)
	cfg := baseCfg(srv.port())
	cfg.Password = "wrong"
	if _, err := Dial(cfg); err == nil {
		t.Fatal("错密码应连接失败")
	}
	if total := srv.pwAttempts.Load() + srv.kiAttempts.Load(); total != 1 {
		t.Fatalf("密码共试了 %d 次（password %d + keyboard-interactive %d），应只试 1 次",
			total, srv.pwAttempts.Load(), srv.kiAttempts.Load())
	}
	// 对密码仍能连上。
	cfg.Password = "pw"
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
}

// 主机密钥确认想多久都行，确认期间不计握手超时。
func TestHostKeyVerifyPausesHandshakeTimer(t *testing.T) {
	srv := startFakeSSH(t)
	cfg := baseCfg(srv.port())
	cfg.Timeout = 300 * time.Millisecond
	cfg.VerifyHostKey = func(_, _ string) error {
		time.Sleep(700 * time.Millisecond)
		return nil
	}
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
}

// 开 shell 挂住应按 Timeout 返回。
func TestOpenShellTimeout(t *testing.T) {
	srv := startFakeSSHAuth(t, false, true)
	cfg := baseCfg(srv.port())
	cfg.Timeout = 300 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := Dial(cfg)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "shell") {
			t.Fatalf("应报开 shell 超时，实际 %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("开 shell 无超时，Dial 挂住了")
	}
}

// 跳板握手计时不能留到连接上：超过 Timeout 后连接仍可用。
func TestJumpConnUsableAfterTimeout(t *testing.T) {
	jump := startFakeSSH(t)
	target := startFakeSSH(t)
	cfg := baseCfg(target.port())
	cfg.Timeout = 500 * time.Millisecond
	j := baseCfg(jump.port())
	j.Timeout = 500 * time.Millisecond
	cfg.Jump = &j
	sess, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	time.Sleep(700 * time.Millisecond)
	if _, _, err := sess.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("超过握手超时后连接应仍可用：%v", err)
	}
}
