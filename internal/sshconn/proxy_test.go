package sshconn

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeProxy 记录代理收到的目标地址，转发到真目标。
type fakeProxy struct {
	addr     string
	port     int
	lastDest atomic.Value // string
}

func pipeBoth(a, b net.Conn) {
	go func() { io.Copy(a, b); a.Close() }()
	io.Copy(b, a)
	b.Close()
}

// startFakeSocks5 起假 SOCKS5：user 为空不认证，否则校验用户名密码。
func startFakeSocks5(t *testing.T, user, pass string) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeProxy{addr: ln.Addr().String(), port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				head := make([]byte, 2)
				if _, err := io.ReadFull(c, head); err != nil || head[0] != 5 {
					return
				}
				methods := make([]byte, int(head[1]))
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				if user != "" {
					c.Write([]byte{5, 2})
					ah := make([]byte, 2)
					if _, err := io.ReadFull(c, ah); err != nil {
						return
					}
					uname := make([]byte, int(ah[1]))
					io.ReadFull(c, uname)
					pl := make([]byte, 1)
					io.ReadFull(c, pl)
					pw := make([]byte, int(pl[0]))
					io.ReadFull(c, pw)
					if string(uname) != user || string(pw) != pass {
						c.Write([]byte{1, 1})
						return
					}
					c.Write([]byte{1, 0})
				} else {
					c.Write([]byte{5, 0})
				}
				req := make([]byte, 4)
				if _, err := io.ReadFull(c, req); err != nil || req[1] != 1 {
					return
				}
				var host string
				switch req[3] {
				case 1:
					ip := make([]byte, 4)
					io.ReadFull(c, ip)
					host = net.IP(ip).String()
				case 3:
					l := make([]byte, 1)
					io.ReadFull(c, l)
					name := make([]byte, int(l[0]))
					io.ReadFull(c, name)
					host = string(name)
				default:
					return
				}
				pb := make([]byte, 2)
				io.ReadFull(c, pb)
				dest := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(pb))))
				f.lastDest.Store(dest)
				up, err := net.DialTimeout("tcp", dest, 5*time.Second)
				if err != nil {
					c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				pipeBoth(c, up)
			}()
		}
	}()
	return f
}

// startFakeHTTPProxy 起假 HTTP CONNECT 代理：user 为空不认证，否则校验 Basic。
func startFakeHTTPProxy(t *testing.T, user, pass string) *fakeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeProxy{addr: ln.Addr().String(), port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				line, err := br.ReadString('\n')
				if err != nil {
					return
				}
				parts := strings.Fields(line)
				if len(parts) < 2 || parts[0] != "CONNECT" {
					c.Write([]byte("HTTP/1.1 405 Method Not Allowed\r\n\r\n"))
					return
				}
				dest := parts[1]
				auth := ""
				for {
					h, err := br.ReadString('\n')
					if err != nil || h == "\r\n" || h == "\n" {
						break
					}
					if strings.HasPrefix(strings.ToLower(h), "proxy-authorization:") {
						auth = strings.TrimSpace(h[len("proxy-authorization:"):])
					}
				}
				if user != "" {
					want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
					if auth != want {
						c.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic\r\n\r\n"))
						return
					}
				}
				f.lastDest.Store(dest)
				up, err := net.DialTimeout("tcp", dest, 5*time.Second)
				if err != nil {
					c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
					return
				}
				defer up.Close()
				c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
				if br.Buffered() > 0 {
					io.Copy(up, br)
				}
				pipeBoth(c, up)
			}()
		}
	}()
	return f
}

func proxyCfg(target *fakeSSH, p *Proxy) Config {
	return Config{Host: "127.0.0.1", Port: target.port(), User: "root",
		Password: "pw", Timeout: 5 * time.Second, Proxy: p, VerifyHostKey: func(string, string) error { return nil }}
}

func TestDialViaSocks5NoAuth(t *testing.T) {
	target := startFakeSSH(t)
	px := startFakeSocks5(t, "", "")
	s, err := Dial(proxyCfg(target, &Proxy{Type: "socks5", Host: "127.0.0.1", Port: px.port}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := px.lastDest.Load(); got != target.addr {
		t.Fatalf("代理目标 = %v，想要 %s", got, target.addr)
	}
}

func TestDialViaSocks5Auth(t *testing.T) {
	target := startFakeSSH(t)
	px := startFakeSocks5(t, "pu", "pp")
	s, err := Dial(proxyCfg(target, &Proxy{Type: "socks5", Host: "127.0.0.1", Port: px.port, User: "pu", Password: "pp"}))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = Dial(proxyCfg(target, &Proxy{Type: "socks5", Host: "127.0.0.1", Port: px.port, User: "pu", Password: "错"}))
	if err == nil || !strings.Contains(err.Error(), "代理认证失败") {
		t.Fatalf("错密码应报代理认证失败，得到 %v", err)
	}
}

func TestDialViaHTTPProxy(t *testing.T) {
	target := startFakeSSH(t)
	px := startFakeHTTPProxy(t, "", "")
	s, err := Dial(proxyCfg(target, &Proxy{Type: "http", Host: "127.0.0.1", Port: px.port}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := px.lastDest.Load(); got != target.addr {
		t.Fatalf("代理目标 = %v，想要 %s", got, target.addr)
	}
}

func TestDialViaHTTPProxyAuth(t *testing.T) {
	target := startFakeSSH(t)
	px := startFakeHTTPProxy(t, "pu", "pp")
	s, err := Dial(proxyCfg(target, &Proxy{Type: "http", Host: "127.0.0.1", Port: px.port, User: "pu", Password: "pp"}))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = Dial(proxyCfg(target, &Proxy{Type: "http", Host: "127.0.0.1", Port: px.port, User: "pu", Password: "错"}))
	if err == nil || !strings.Contains(err.Error(), "代理认证失败") {
		t.Fatalf("407 应报代理认证失败，得到 %v", err)
	}
}

// 代理在最外层：先经代理连跳板，跳板再拨目标。
func TestDialProxyPlusJump(t *testing.T) {
	jump := startFakeSSH(t)
	target := startFakeSSH(t)
	px := startFakeSocks5(t, "", "")
	cfg := proxyCfg(target, &Proxy{Type: "socks5", Host: "127.0.0.1", Port: px.port})
	cfg.Jump = &Config{Name: "跳板", Host: "127.0.0.1", Port: jump.port(), User: "root", Password: "pw", VerifyHostKey: func(string, string) error { return nil }}
	s, err := Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := px.lastDest.Load(); got != jump.addr {
		t.Fatalf("代理应拨跳板 %s，实际 %v", jump.addr, got)
	}
	if jump.directCount.Load() == 0 {
		t.Fatal("目标应经跳板 direct-tcpip 拨出")
	}
}

func TestDialProxyUnreachable(t *testing.T) {
	target := startFakeSSH(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	_, err = Dial(proxyCfg(target, &Proxy{Type: "socks5", Host: "127.0.0.1", Port: deadPort}))
	if err == nil || !strings.Contains(err.Error(), "代理") {
		t.Fatalf("代理连不上应报代理错误，得到 %v", err)
	}
}
