package main

import (
	"testing"

	"github.com/Abcd789JK/liteshell/internal/store"
)

func TestParseFwdEdit(t *testing.T) {
	r, field, err := parseFwdEdit(store.ForwardLocal, "127.0.0.1", "8080", "example.com", "80", true)
	if err != nil || r.ListenPort != 8080 || r.TargetPort != 80 || r.Disabled {
		t.Errorf("合法规则应解析成功：%+v field=%s err=%v", r, field, err)
	}
	// 动态不看目标，禁用落字段。
	r, _, err = parseFwdEdit(store.ForwardDynamic, "", "1080", "", "", false)
	if err != nil || !r.Disabled || r.ListenAddr != "127.0.0.1" {
		t.Errorf("动态禁用规则：%+v err=%v", r, err)
	}
	bad := []struct {
		typ, la, lp, ta, tp, field string
	}{
		{store.ForwardLocal, "127.0.0.1", "abc", "a", "80", "监听端口"},
		{store.ForwardLocal, "127.0.0.1", "70000", "a", "80", "监听端口"},
		{store.ForwardLocal, "127.0.0.1", "8080", "", "80", "目标地址"},
		{store.ForwardLocal, "127.0.0.1", "8080", "a", "x", "目标端口"},
		{store.ForwardRemote, "127.0.0.1", "9000", "a", "0", "目标端口"},
	}
	for _, b := range bad {
		if _, field, err := parseFwdEdit(b.typ, b.la, b.lp, b.ta, b.tp, true); err == nil || field != b.field {
			t.Errorf("坏输入 %+v 应报 %s，实际 field=%s err=%v", b, b.field, field, err)
		}
	}
}
