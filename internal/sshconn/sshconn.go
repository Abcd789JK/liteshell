// Package sshconn 负责 SSH 连接参数解析与会话拨号。
package sshconn

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Config 是一次 SSH 连接的参数。
type Config struct {
	Name string // 连接名，错误信息里区分跳板/目标用
	Host string
	Port int
	User string
	Key  string // 私钥文件路径，与 Password 至少设一个
	// KeyPassphrase 私钥口令，从系统钥匙串来，不落盘不进日志。
	KeyPassphrase string
	Password      string // 登录密码，不落盘不进日志
	Proxy         string // CONNECT 代理 URL，可空
	// Timeout 拨号与 SSH 握手超时，<=0 用默认 15 秒。
	Timeout time.Duration
	// Keepalive 保活间隔，>0 时连接成功后定时发 keepalive 请求；<=0 关。
	Keepalive time.Duration
	// VerifyHostKey 核对主机密钥指纹，返回错误就断开；nil 时只记录不校验。
	VerifyHostKey func(hostport, fingerprint string) error
	// Jump 跳板机参数，设了就先连跳板再经它拨目标；跳板自身不能再带跳板。
	Jump *Config
	// Forwards 端口转发规则，连接建立后自动启动，失败只记状态不拖垮连接。
	Forwards []ForwardRule
}

// timeout 实际用的拨号/握手超时。
func (c Config) timeout() time.Duration {
	if c.Timeout <= 0 {
		return 15 * time.Second
	}
	return c.Timeout
}

// Session 是一个带 PTY 的 SSH shell 会话，可直接当终端的 Conn 用。
type Session struct {
	client     *ssh.Client
	jumpClient *ssh.Client
	fwdClosers []io.Closer
	fwdStatus  []ForwardStatus
	sess       *ssh.Session
	stdin      io.WriteCloser
	stdout     io.Reader
	// done 关闭时停保活 goroutine；没开保活为 nil。
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	// HostKeyFingerprint 是本次连接看到的主机密钥指纹。
	HostKeyFingerprint string
}

func (s *Session) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *Session) Write(p []byte) (int, error) { return s.stdin.Write(p) }

// Resize 把终端尺寸同步给远程 PTY。
func (s *Session) Resize(cols, rows int) error {
	return s.sess.WindowChange(rows, cols)
}

// SSHClient 暴露底层连接，SFTP 在同一条连接上开通道用。
func (s *Session) SSHClient() *ssh.Client { return s.client }

// Close 关会话与连接并停保活；重复调用安全，返回第一次的结果。
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		if s.done != nil {
			close(s.done)
		}
		if s.sess != nil {
			_ = s.sess.Close()
		}
		for _, c := range s.fwdClosers {
			c.Close()
		}
		if s.client != nil {
			s.closeErr = s.client.Close()
		}
		if s.jumpClient != nil {
			s.jumpClient.Close()
		}
	})
	return s.closeErr
}

// startKeepalive 连接成功后起保活 goroutine，Close 时停。
func (s *Session) startKeepalive(interval time.Duration) {
	if interval <= 0 {
		return
	}
	s.done = make(chan struct{})
	go keepaliveLoop(s.done, interval, func() error {
		_, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil)
		return err
	})
}

// keepaliveLoop 每间隔发一次保活请求；发送失败或 done 关闭就退出。
func keepaliveLoop(done <-chan struct{}, interval time.Duration, send func() error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if err := send(); err != nil {
				return
			}
		}
	}
}

// Run 在同一连接上另开会话跑一条命令（监控采集、无头测试用），10 秒超时。
func (s *Session) Run(cmd string) (string, error) {
	return s.RunTimeout(cmd, 10*time.Second)
}

// RunTimeout 同 Run，超时自定（打包/复制/快速删除这类慢命令用）。
// timeout<=0 不设超时，等命令自己结束。
func (s *Session) RunTimeout(cmd string, timeout time.Duration) (string, error) {
	sess, err := s.client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	type result struct {
		out []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		out, err := sess.CombinedOutput(cmd)
		ch <- result{out, err}
	}()
	if timeout <= 0 {
		r := <-ch
		return string(r.out), r.err
	}
	select {
	case r := <-ch:
		return string(r.out), r.err
	case <-time.After(timeout):
		sess.Close()
		return "", fmt.Errorf("命令超时")
	}
}

// Dial 按 cfg 建 SSH 连接并开 PTY shell；带跳板时先连跳板再经它拨目标，
// 终端、SFTP、监控、转发全走目标连接这一条链路。
func Dial(cfg Config) (*Session, error) {
	s := &Session{}
	var via *ssh.Client
	if cfg.Jump != nil {
		if cfg.Jump.Jump != nil {
			return nil, fmt.Errorf("跳板机不能再带跳板")
		}
		jumpCfg := *cfg.Jump
		if jumpCfg.Timeout <= 0 {
			jumpCfg.Timeout = cfg.Timeout
		}
		jc, _, err := dialClient(jumpCfg, nil)
		if err != nil {
			name := jumpCfg.Name
			if name == "" {
				name = jumpCfg.Host
			}
			return nil, fmt.Errorf("跳板机「%s」连接失败: %w", name, err)
		}
		via = jc
		s.jumpClient = jc
	}
	client, fp, err := dialClient(cfg, via)
	if err != nil {
		if s.jumpClient != nil {
			s.jumpClient.Close()
			if cfg.Jump != nil {
				return nil, fmt.Errorf("经跳板机连接目标失败: %w", err)
			}
		}
		return nil, err
	}
	s.client = client
	s.HostKeyFingerprint = fp
	s.sess, err = s.client.NewSession()
	if err != nil {
		s.Close()
		return nil, err
	}
	s.stdin, err = s.sess.StdinPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	s.stdout, err = s.sess.StdoutPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	// PTY 下远程 stderr 并入 stdout，不用单独接。
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := s.sess.RequestPty("xterm-256color", 24, 80, modes); err != nil {
		s.Close()
		return nil, fmt.Errorf("请求 PTY: %w", err)
	}
	if err := s.sess.Shell(); err != nil {
		s.Close()
		return nil, fmt.Errorf("开 shell: %w", err)
	}
	s.startForwards(cfg.Forwards)
	s.startKeepalive(cfg.Keepalive)
	return s, nil
}

// dialClient 建一条 SSH 客户端连接；via 非空时经跳板 direct-tcpip 拨号。
// 返回客户端与主机密钥指纹，主机密钥确认按 cfg.VerifyHostKey 各自生效。
func dialClient(cfg Config, via *ssh.Client) (*ssh.Client, string, error) {
	var auth []ssh.AuthMethod
	if cfg.Key != "" {
		keyBytes, err := os.ReadFile(cfg.Key)
		if err != nil {
			return nil, "", fmt.Errorf("读私钥: %w", err)
		}
		var signer ssh.Signer
		if cfg.KeyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(cfg.KeyPassphrase))
			if err != nil {
				return nil, "", fmt.Errorf("解析私钥（口令可能不对，去密钥管理里改）: %w", err)
			}
		} else {
			signer, err = ssh.ParsePrivateKey(keyBytes)
			if err != nil {
				return nil, "", fmt.Errorf("解析私钥（若私钥有口令，去密钥管理登记并填口令）: %w", err)
			}
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auth = append(auth, ssh.Password(cfg.Password))
		auth = append(auth, ssh.KeyboardInteractive(
			func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = cfg.Password
				}
				return answers, nil
			}))
	}
	fingerprint := ""
	clientCfg := &ssh.ClientConfig{
		User:    cfg.User,
		Auth:    auth,
		Timeout: cfg.timeout(),
		HostKeyCallback: func(hostport string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint = ssh.FingerprintSHA256(key)
			if cfg.VerifyHostKey != nil {
				return cfg.VerifyHostKey(hostport, fingerprint)
			}
			return nil
		},
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	var conn net.Conn
	var err error
	switch {
	case via != nil:
		conn, err = via.Dial("tcp", addr)
	case cfg.Proxy != "":
		conn, err = dialViaProxy(cfg.Proxy, addr, cfg.timeout())
	default:
		conn, err = net.DialTimeout("tcp", addr, cfg.timeout())
	}
	if err != nil {
		return nil, "", fmt.Errorf("拨号: %w", err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, clientCfg)
	if err != nil {
		conn.Close()
		return nil, "", fmt.Errorf("SSH 握手: %w", err)
	}
	return ssh.NewClient(sshConn, chans, reqs), fingerprint, nil
}

// dialViaProxy 经 HTTP CONNECT 代理拨到 addr，代理凭据不进日志。
func dialViaProxy(proxyURL, addr string, timeout time.Duration) (net.Conn, error) {
	u, err := url.Parse(proxyURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("代理地址不合法")
	}
	conn, err := net.DialTimeout("tcp", u.Host, timeout)
	if err != nil {
		return nil, err
	}
	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: make(http.Header),
	}
	if u.User != nil {
		pw, _ := u.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + pw))
		req.Header.Set("Proxy-Authorization", "Basic "+cred)
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("代理 CONNECT 返回 %s", resp.Status)
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// bufferedConn 把代理响应后已缓冲的字节接回去。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
