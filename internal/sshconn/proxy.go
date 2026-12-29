package sshconn

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	xproxy "golang.org/x/net/proxy"
)

// Proxy 是代理参数，Type 为 socks5 或 http；密码不落盘不进日志。
type Proxy struct {
	Type     string
	Host     string
	Port     int
	User     string
	Password string
}

func (p *Proxy) addr() string { return net.JoinHostPort(p.Host, strconv.Itoa(p.Port)) }

// dialProxy 经代理拨目标地址，超时与直连共用一份。
func dialProxy(p *Proxy, addr string, timeout time.Duration) (net.Conn, error) {
	switch p.Type {
	case "socks5":
		return dialSocks5(p, addr, timeout)
	case "http":
		return dialHTTPConnect(p, addr, timeout)
	default:
		return nil, fmt.Errorf("代理类型不对：%s", p.Type)
	}
}

func dialSocks5(p *Proxy, addr string, timeout time.Duration) (net.Conn, error) {
	var auth *xproxy.Auth
	if p.User != "" {
		auth = &xproxy.Auth{User: p.User, Password: p.Password}
	}
	// 总截止一份：连代理 + SOCKS 握手合计不超 timeout，
	// 不给拨号器和 ctx 各一份叠加成两倍。
	deadline := time.Now().Add(timeout)
	d, err := xproxy.SOCKS5("tcp", p.addr(), auth, &net.Dialer{Deadline: deadline})
	if err != nil {
		return nil, fmt.Errorf("代理地址不对: %w", err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	conn, err := d.(xproxy.ContextDialer).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, proxyErr(p, err)
	}
	return conn, nil
}

func dialHTTPConnect(p *Proxy, addr string, timeout time.Duration) (net.Conn, error) {
	// 总截止一份：TCP 连接 + CONNECT 往返合计不超 timeout，
	// 连接耗掉的时间从握手预算里扣，不重新给满一份。
	deadline := time.Now().Add(timeout)
	conn, err := net.DialTimeout("tcp", p.addr(), time.Until(deadline))
	if err != nil {
		return nil, proxyErr(p, err)
	}
	conn.SetDeadline(deadline)
	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Connection: keep-alive\r\n", addr, addr)
	if p.User != "" {
		cred := base64.StdEncoding.EncodeToString([]byte(p.User + ":" + p.Password))
		fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", cred)
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		conn.Close()
		return nil, proxyErr(p, err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
	if err != nil {
		conn.Close()
		return nil, proxyErr(p, err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusProxyAuthRequired {
		conn.Close()
		return nil, fmt.Errorf("代理认证失败：检查代理用户名和密码（%s）", p.addr())
	}
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("代理拒绝连接：%s 返回 %d", p.addr(), resp.StatusCode)
	}
	conn.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

// bufferedConn 先读 CONNECT 响应后缓冲里剩下的字节，再读连接本身。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// proxyErr 把代理拨号错误翻成人话，原始错误留尾巴给详情看。
func proxyErr(p *Proxy, err error) error {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "authentication") || strings.Contains(msg, "auth"):
		return fmt.Errorf("代理认证失败：检查代理用户名和密码（%s）: %w", p.addr(), err)
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "deadline exceeded"):
		return fmt.Errorf("代理连接超时：%s 没响应，检查代理地址和端口: %w", p.addr(), err)
	case strings.Contains(msg, "connection refused"):
		return fmt.Errorf("代理连不上：%s 拒绝连接，代理可能没启动或端口不对: %w", p.addr(), err)
	default:
		return fmt.Errorf("代理连不上：经 %s 拨号失败: %w", p.addr(), err)
	}
}
