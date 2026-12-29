// Package sshconn 负责 SSH 连接参数解析与会话拨号。
package sshconn

import (
	"context"
	"fmt"
	"io"
	"net"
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
	// KeyPassphrase 私钥口令，从系统凭据库来，不落盘不进日志。
	KeyPassphrase string
	Password      string // 登录密码，不落盘不进日志
	// Timeout 拨号与 SSH 握手超时，<=0 用默认 15 秒。
	Timeout time.Duration
	// Keepalive 保活间隔，>0 时连接成功后定时发 keepalive 请求；<=0 关。
	Keepalive time.Duration
	// VerifyHostKey 核对主机密钥指纹，返回错误就断开；nil 时拒绝连接（fail-closed）。
	VerifyHostKey func(hostport, fingerprint string) error
	// Jump 跳板机参数，设了就先连跳板再经它拨目标；跳板自身不能再带跳板。
	Jump *Config
	// Proxy 代理参数，设了就先经代理拨号；带跳板时代理拨跳板（最外层）。
	Proxy *Proxy
	// Forwards 端口转发规则，连接建立后自动启动，失败只记状态不拖垮连接。
	Forwards []ForwardRule

	deadline time.Time // Dial 内部总截止（跳板+目标+握手合计），零为不限
}

// timeout 实际用的拨号/握手超时。
func (c Config) timeout() time.Duration {
	if c.Timeout <= 0 {
		return 15 * time.Second
	}
	return c.Timeout
}

// stageTimeout 本阶段可用时长：单阶段上限与总截止剩余取小。
func (c Config) stageTimeout() time.Duration {
	t := c.timeout()
	if !c.deadline.IsZero() {
		if remain := time.Until(c.deadline); remain < t {
			t = remain
		}
	}
	if t <= 0 {
		t = time.Millisecond
	}
	return t
}

// Session 是一个带 PTY 的 SSH shell 会话，可直接当终端的 Conn 用。
type Session struct {
	client     *ssh.Client
	jumpClient *ssh.Client
	fwdMu      sync.Mutex
	fwdClosers []forwardCloser
	fwdConns   map[net.Conn]struct{} // 已建立的转发连接，关闭时全断
	fwdStatus  []ForwardStatus
	fwdClosed  bool
	fwdActive  int // 当前转发连接数，上限 maxForwardConns
	sess       *ssh.Session
	stdin      io.WriteCloser
	stdout     io.Reader
	// done 关闭时停保活 goroutine；没开保活为 nil。
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	// HostKeyFingerprint 是本次连接看到的主机密钥指纹。
	HostKeyFingerprint string
	HostPort           string // 目标 host:port
	User               string
}

// Identity 连接身份串（指纹+hostport+用户），续传 meta 防跨服务器拼接用。
func (s *Session) Identity() string {
	return s.HostKeyFingerprint + "|" + s.HostPort + "|" + s.User
}

func (s *Session) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *Session) Write(p []byte) (int, error) { return s.stdin.Write(p) }

// Resize 把终端尺寸同步给远程 PTY。
func (s *Session) Resize(cols, rows int) error {
	return s.sess.WindowChange(rows, cols)
}

// SSHClient 暴露底层连接，SFTP 在同一条连接上开通道用。
func (s *Session) SSHClient() *ssh.Client { return s.client }

// forwardCloser 转发监听关闭项；远程监听关闭要等服务器回复，单独标记异步关。
type forwardCloser struct {
	closer io.Closer
	remote bool
}

// Close 关会话与连接并停保活；重复调用安全，返回第一次的结果。
// 先关 SSH 连接打断半死连接上的全局请求，再关转发与 shell，
// 不让 cancel-tcpip-forward 无回复时把关闭和重连一起堵住。
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		if s.done != nil {
			close(s.done)
		}
		if s.client != nil {
			s.closeErr = s.client.Close()
		}
		if s.jumpClient != nil {
			s.jumpClient.Close()
		}
		s.CloseForwards()
		if s.sess != nil {
			_ = s.sess.Close()
		}
	})
	return s.closeErr
}

// CloseForwards 只关端口转发监听，重复调用安全；重连拨号前先关旧会话的，
// 不然本地/动态转发端口还被旧监听占着，新会话起不来。
func (s *Session) CloseForwards() {
	s.fwdMu.Lock()
	if s.fwdClosed {
		s.fwdMu.Unlock()
		return
	}
	s.fwdClosed = true
	closers := s.fwdClosers
	s.fwdClosers = nil
	conns := make([]net.Conn, 0, len(s.fwdConns))
	for c := range s.fwdConns {
		conns = append(conns, c)
	}
	s.fwdConns = nil
	for i := range s.fwdStatus {
		s.fwdStatus[i].Active = false
	}
	s.fwdMu.Unlock()
	for _, c := range conns {
		c.Close()
	}
	for _, c := range closers {
		if c.remote {
			// 远程监听 Close 要发 cancel 并等回复，半死连接永不回复；
			// 异步关不堵主线程，连接本体关闭后它会自行报错退出。
			go c.closer.Close()
		} else {
			c.closer.Close()
		}
	}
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
	}, func() { s.Close() })
}

// keepaliveLoop 每间隔发一次保活请求；报错或一个间隔内没回复就调 onFail 关连接，
// 让静默断线走既有断线/自动重连路径，而不是一直显示已连接。
func keepaliveLoop(done <-chan struct{}, interval time.Duration, send func() error, onFail func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			errCh := make(chan error, 1)
			go func() { errCh <- send() }()
			select {
			case <-done:
				return
			case err := <-errCh:
				if err != nil {
					if onFail != nil {
						onFail()
					}
					return
				}
			case <-time.After(interval):
				if onFail != nil {
					onFail()
				}
				return
			}
		}
	}
}

// limitedBuffer 输出上限缓冲：超限截断并记标记。
// stdout/stderr 两个流并发写同一缓冲，写入要加锁。
type limitedBuffer struct {
	mu        sync.Mutex
	buf       []byte
	truncated bool
}

const maxCmdOutput = 4 << 20

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if remain := maxCmdOutput - len(b.buf); remain > 0 {
		if len(p) > remain {
			b.buf = append(b.buf, p[:remain]...)
			b.truncated = true
		} else {
			b.buf = append(b.buf, p...)
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

// runLimited 跑命令合并输出，上限 4MB，超限报错不撑爆内存。
func runLimited(sess *ssh.Session, cmd string) ([]byte, error) {
	var buf limitedBuffer
	sess.Stdout = &buf
	sess.Stderr = &buf
	err := sess.Run(cmd)
	if buf.truncated {
		return buf.buf, fmt.Errorf("命令输出超过 4MB，已截断")
	}
	return buf.buf, err
}

// Run 在同一连接上另开会话跑一条命令（监控采集、无头测试用），10 秒超时。
func (s *Session) Run(cmd string) (string, error) {
	return s.RunTimeout(cmd, 10*time.Second)
}

// RunTimeout 同 Run，超时自定（打包/复制/快速删除这类慢命令用）。
// timeout<=0 不设超时，等命令自己结束。超时覆盖 NewSession：
// 半死连接开通道卡住也按时返回，不拖死监控循环。
func (s *Session) RunTimeout(cmd string, timeout time.Duration) (string, error) {
	return runCmdCore(context.Background(), timeout, s.cmdWork(cmd))
}

// RunCtx 跑远程命令，ctx 取消时关 SSH 会话通道，服务器随之终止命令
// （打包/解压取消不再让远程 tar 继续跑）。取消同样覆盖 NewSession。
func (s *Session) RunCtx(ctx context.Context, cmd string) (string, error) {
	return runCmdCore(ctx, 0, s.cmdWork(cmd))
}

// cmdWork 组装一次远程命令的执行体：开通道后先登记 closer，
// 登记时已被放弃（超时/取消）就自己关通道、不跑命令。
func (s *Session) cmdWork(cmd string) func(reg func(io.Closer) bool) (string, error) {
	return func(reg func(io.Closer) bool) (string, error) {
		sess, err := s.client.NewSession()
		if err != nil {
			return "", err
		}
		if !reg(sess) {
			sess.Close()
			return "", fmt.Errorf("命令已取消")
		}
		defer sess.Close()
		out, err := runLimited(sess, cmd)
		return string(out), err
	}
}

// runCmdCore 整体 goroutine + 超时/取消返回：NewSession 卡住时
// 调用方先返回，迟到的通道由执行体登记失败后自行关闭。
// 卡在 NewSession 本身的 goroutine 只能等连接被关或服务器回复
// （与 files.NewTimeout 同一限制），但不再阻塞调用方。
func runCmdCore(ctx context.Context, timeout time.Duration,
	work func(reg func(io.Closer) bool) (string, error)) (string, error) {
	type result struct {
		out string
		err error
	}
	ch := make(chan result, 1)
	var mu sync.Mutex
	var closer io.Closer
	abandoned := false
	reg := func(c io.Closer) bool {
		mu.Lock()
		defer mu.Unlock()
		if abandoned {
			return false
		}
		closer = c
		return true
	}
	abandon := func() {
		mu.Lock()
		abandoned = true
		c := closer
		mu.Unlock()
		if c != nil {
			c.Close()
		}
	}
	go func() {
		out, err := work(reg)
		ch <- result{out, err}
	}()
	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	select {
	case r := <-ch:
		return r.out, r.err
	case <-timer:
		abandon()
		return "", fmt.Errorf("命令超时")
	case <-ctx.Done():
		abandon()
		return "", ctx.Err()
	}
}

// Dial 按 cfg 建 SSH 连接并开 PTY shell；带跳板时先连跳板再经它拨目标，
// 终端、SFTP、监控、转发全走目标连接这一条链路。
func Dial(cfg Config) (*Session, error) {
	// 总截止 2 倍单阶段超时：跳板/目标/握手/open shell 不再各一份叠加。
	cfg.deadline = time.Now().Add(2 * cfg.timeout())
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
		// 总截止无条件继承：跳板自带 Timeout 时也不能另起一份
		// 总预算，否则跳板+目标叠加、确认顺延也带不回来。
		jumpCfg.deadline = cfg.deadline
		if cfg.Proxy != nil {
			jumpCfg.Proxy = cfg.Proxy // 代理在最外层，先拨跳板
		}
		jc, _, err := dialClient(&jumpCfg, nil)
		if err != nil {
			name := jumpCfg.Name
			if name == "" {
				name = jumpCfg.Host
			}
			return nil, fmt.Errorf("跳板机「%s」连接失败: %w", name, err)
		}
		if !jumpCfg.deadline.IsZero() {
			cfg.deadline = jumpCfg.deadline // 跳板确认暂停顺延的总截止带回来
		}
		via = jc
		s.jumpClient = jc
	}
	client, fp, err := dialClient(&cfg, via)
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
	s.HostPort = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	s.User = cfg.User
	if err := s.openShell(cfg.stageTimeout()); err != nil {
		s.Close()
		return nil, err
	}
	s.startForwards(cfg.Forwards, cfg.deadline, cfg.timeout())
	s.startKeepalive(cfg.Keepalive)
	return s, nil
}

// openShell 开 PTY shell，超时关连接返回，不无限挂在连接中。
func (s *Session) openShell(timeout time.Duration) error {
	type result struct {
		sess   *ssh.Session
		stdin  io.WriteCloser
		stdout io.Reader
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		var r result
		r.sess, r.err = s.client.NewSession()
		if r.err == nil {
			r.stdin, r.err = r.sess.StdinPipe()
		}
		if r.err == nil {
			r.stdout, r.err = r.sess.StdoutPipe()
		}
		if r.err == nil {
			// PTY 下远程 stderr 并入 stdout，不用单独接。
			modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
			if err := r.sess.RequestPty("xterm-256color", 24, 80, modes); err != nil {
				r.err = fmt.Errorf("请求 PTY: %w", err)
			}
		}
		if r.err == nil {
			if err := r.sess.Shell(); err != nil {
				r.err = fmt.Errorf("开 shell: %w", err)
			}
		}
		ch <- r
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			if r.sess != nil {
				r.sess.Close()
			}
			return r.err
		}
		s.sess, s.stdin, s.stdout = r.sess, r.stdin, r.stdout
		return nil
	case <-time.After(timeout):
		s.client.Close() // 打断挂住的开 shell，goroutine 随后自己退出
		return fmt.Errorf("开 shell 超时")
	}
}

// dialClient 建一条 SSH 客户端连接；via 非空时经跳板 direct-tcpip 拨号。
// 返回客户端与主机密钥指纹，主机密钥确认按 cfg.VerifyHostKey 各自生效。
func dialClient(cfg *Config, via *ssh.Client) (*ssh.Client, string, error) {
	var auth []ssh.AuthMethod
	if cfg.Key != "" {
		keyBytes, err := readLimitedFile(cfg.Key, 1<<20)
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
		// 先 keyboard-interactive（PAM 服务器靠它），password 兜底；
		// 同一密码只试一次，错了不再换一种方法重发，免得触发 fail2ban。
		tried := false
		auth = append(auth, ssh.KeyboardInteractive(
			func(_, _ string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				// 密码全程只发一次：多轮挑战第二轮不再把
				// 密码当 OTP 重发；只答 echo=false 的问题。
				if !tried {
					for i := range questions {
						if i < len(echos) && !echos[i] {
							tried = true
							answers[i] = cfg.Password
							break
						}
					}
				}
				return answers, nil
			}))
		auth = append(auth, ssh.PasswordCallback(func() (string, error) {
			if tried {
				return "", fmt.Errorf("密码已试过")
			}
			tried = true
			return cfg.Password, nil
		}))
	}
	// 主机密钥弹窗确认期间暂停握手计时，用户想多久都行。
	// pause/resume 走同一条有序通道：快速校验时两事件背靠背，
	// 分开两条通道 select 可能先取 resume 再取 pause，计时器被永久停掉。
	pauseEvents := make(chan bool, 4) // true=暂停 false=恢复
	fingerprint := ""
	clientCfg := &ssh.ClientConfig{
		User:    cfg.User,
		Auth:    auth,
		Timeout: cfg.stageTimeout(),
		HostKeyCallback: func(hostport string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint = ssh.FingerprintSHA256(key)
			if cfg.VerifyHostKey == nil {
				return fmt.Errorf("未设置主机密钥校验，拒绝连接")
			}
			pauseEvents <- true
			defer func() { pauseEvents <- false }()
			return cfg.VerifyHostKey(hostport, fingerprint)
		},
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	var conn net.Conn
	var err error
	switch {
	case via != nil:
		conn, err = dialVia(via, addr, cfg.stageTimeout())
	case cfg.Proxy != nil:
		conn, err = dialProxy(cfg.Proxy, addr, cfg.stageTimeout())
	default:
		conn, err = net.DialTimeout("tcp", addr, cfg.stageTimeout())
	}
	if err != nil {
		if cfg.Proxy != nil && via == nil {
			return nil, "", err // 代理错误已是人话，不再套一层
		}
		return nil, "", fmt.Errorf("拨号: %w", err)
	}
	// ClientConfig.Timeout 只管 TCP 拨号，握手要自己计时；
	// 跳板通道不支持 SetDeadline，只能 goroutine + 关连接打断。
	type hsResult struct {
		conn  ssh.Conn
		chans <-chan ssh.NewChannel
		reqs  <-chan *ssh.Request
		err   error
	}
	resCh := make(chan hsResult, 1)
	go func() {
		c, chans, reqs, err := ssh.NewClientConn(conn, addr, clientCfg)
		resCh <- hsResult{c, chans, reqs, err}
	}()
	timer := time.NewTimer(cfg.stageTimeout())
	defer timer.Stop()
	var pauseStart time.Time
	paused := false
	applyPause := func(pause bool) {
		if pause && !paused {
			paused = true
			pauseStart = time.Now()
			timer.Stop()
		} else if !pause && paused {
			paused = false
			// 确认花的时间不算进总截止，不然确认久了开 shell 只剩 1ms。
			if !cfg.deadline.IsZero() && !pauseStart.IsZero() {
				cfg.deadline = cfg.deadline.Add(time.Since(pauseStart))
			}
			timer.Reset(cfg.stageTimeout())
		}
	}
	for {
		select {
		case r := <-resCh:
			if r.err != nil {
				conn.Close()
				return nil, "", fmt.Errorf("SSH 握手: %w", r.err)
			}
			return ssh.NewClient(r.conn, r.chans, r.reqs), fingerprint, nil
		case pause := <-pauseEvents:
			applyPause(pause)
		case <-timer.C:
			// 计时与暂停同时就绪时先处理已排队的暂停事件，
			// 不在弹窗刚出时误报握手超时。
			select {
			case pause := <-pauseEvents:
				applyPause(pause)
				if paused {
					continue
				}
			default:
			}
			conn.Close()
			return nil, "", fmt.Errorf("SSH 握手: 超时")
		}
	}
}

// dialVia 经跳板 direct-tcpip 拨号，超时关跳板连接打断（整条链反正失败）。
func dialVia(via *ssh.Client, addr string, timeout time.Duration) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := via.Dial("tcp", addr)
		ch <- result{conn, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-time.After(timeout):
		via.Close()
		return nil, fmt.Errorf("经跳板拨号超时")
	}
}

// readLimitedFile 限大小读文件（私钥）。
func readLimitedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("文件太大（超过 %d 字节）", limit)
	}
	return data, nil
}
