package main

import (
	"errors"
	"strings"
	"testing"
)

func TestConnectError(t *testing.T) {
	cases := []struct{ raw, title, human string }{
		{"ssh: unable to authenticate, attempted methods [none password]", "认证失败", "密码或密钥不对"},
		{"dial tcp 192.0.2.10:22: connect: connection refused", "连不上", "拒绝连接"},
		{"dial tcp 192.0.2.10:22: i/o timeout", "连不上", "连接超时"},
		{"dial tcp: lookup example.invalid: no such host", "连不上", "解析不了"},
		{"something else", "连不上", "操作没完成"},
	}
	for _, c := range cases {
		title, human := connectError(errors.New(c.raw), "root@192.0.2.10:22")
		if !strings.Contains(title, c.title) || !strings.Contains(human, c.human) {
			t.Errorf("%q -> %q / %q", c.raw, title, human)
		}
	}
}
