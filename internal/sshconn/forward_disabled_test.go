package sshconn

import (
	"fmt"
	"net"
	"testing"
	"time"
)

func TestStartForwardsSkipsDisabled(t *testing.T) {
	// 占一个端口，禁用规则指着它也不应报失败；启用规则同端口应失败。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	s := &Session{}
	s.startForwards([]ForwardRule{
		{Type: ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: port, TargetAddr: "127.0.0.1", TargetPort: 80, Disabled: true},
		{Type: ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: port, TargetAddr: "127.0.0.1", TargetPort: 80},
	}, time.Time{}, time.Second)
	st := s.ForwardStatus()
	if len(st) != 2 {
		t.Fatalf("状态应有 2 条，实际 %d", len(st))
	}
	if st[0].Active || st[0].Err != "" {
		t.Errorf("禁用规则应不启动不报错，实际 %+v", st[0])
	}
	if st[1].Active || st[1].Err == "" {
		t.Errorf("启用规则端口被占应报失败，实际 %+v", st[1])
	}
	fmt.Println(st[0].Rule.Describe())
}
