package main

import "io"

// termConn 包一层会话连接：终端首行显示「已连接成功」，
// 连接结束时在末尾显示「已断开连接」，替代框架英文 [Disconnected]。
type termConn struct {
	io.ReadWriteCloser
	pending []byte // 待读的注入文案
	eof     bool   // 会话已结束，注入文案读完后返回 EOF
	last    byte   // 会话输出的最后一个字节，决定断开文案前要不要换行
	seen    bool
}

func newTermConn(c io.ReadWriteCloser) *termConn {
	return &termConn{
		ReadWriteCloser: c,
		pending:         []byte("\x1b[0;2m[已连接成功]\x1b[0m\r\n"),
	}
}

func (c *termConn) Read(p []byte) (int, error) {
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	if c.eof {
		return 0, io.EOF
	}
	n, err := c.ReadWriteCloser.Read(p)
	if n > 0 {
		c.last, c.seen = p[n-1], true
	}
	if err != nil {
		c.eof = true
		msg := "\x1b[0;2m[已断开连接]\x1b[0m"
		if !c.seen || c.last != '\n' {
			msg = "\r\n" + msg
		}
		c.pending = []byte(msg)
		if n > 0 {
			return n, nil // 先把会话数据读完，下一读给断开文案
		}
		return c.Read(p)
	}
	return n, nil
}

// Resize 透传给会话，框架靠它把终端尺寸告诉远端。
func (c *termConn) Resize(cols, rows int) error {
	if r, ok := c.ReadWriteCloser.(interface{ Resize(int, int) error }); ok {
		return r.Resize(cols, rows)
	}
	return nil
}
