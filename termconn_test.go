package main

import (
	"io"
	"strings"
	"testing"
)

type fakeConn struct {
	data   []byte
	resize [2]int
}

func (f *fakeConn) Read(p []byte) (int, error) {
	if len(f.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, nil
}
func (f *fakeConn) Write(p []byte) (int, error) { return len(p), nil }
func (f *fakeConn) Close() error                { return nil }
func (f *fakeConn) Resize(cols, rows int) error {
	f.resize = [2]int{cols, rows}
	return nil
}

// 终端首行已连接成功、末行已断开连接，全中文无英文状态文案。
func TestTermConnChineseStatus(t *testing.T) {
	for _, out := range []string{"root@host:~# ", "Welcome\nroot@host:~#\n", ""} {
		c := newTermConn(&fakeConn{data: []byte(out)})
		got, err := io.ReadAll(c)
		if err != nil {
			t.Fatal(err)
		}
		s := string(got)
		if !strings.Contains(s, "[已连接成功]") || !strings.Contains(s, "[已断开连接]") {
			t.Fatalf("out=%q got=%q", out, s)
		}
		if strings.Contains(s, "Disconnected") || strings.Contains(s, "Connected") {
			t.Fatalf("还有英文状态文案: %q", s)
		}
		if strings.Index(s, "[已连接成功]") > strings.Index(s, "[已断开连接]") {
			t.Fatalf("顺序不对: %q", s)
		}
	}
}

func TestTermConnResizePassthrough(t *testing.T) {
	f := &fakeConn{}
	if err := newTermConn(f).Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if f.resize != [2]int{120, 40} {
		t.Fatalf("resize 没透传: %v", f.resize)
	}
}
