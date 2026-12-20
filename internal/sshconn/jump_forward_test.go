package sshconn

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeSSH 是内存假 SSH 服务：密码登录、shell 通道、direct-tcpip 转发、
// tcpip-forward 远程转发。directCount 记录经它拨出的连接数。
type fakeSSH struct {
	addr        string
	directCount atomic.Int32
	ln          net.Listener
}

func startFakeSSH(t *testing.T) *fakeSSH {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == "pw" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{addr: ln.Addr().String(), ln: ln}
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
			if req.Type == "tcpip-forward" {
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
	return Config{Host: "127.0.0.1", Port: port, User: "root", Password: "pw", Timeout: 5 * time.Second}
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
