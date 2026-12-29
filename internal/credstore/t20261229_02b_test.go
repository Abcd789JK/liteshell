package credstore

import "testing"

func TestBindV2bAndLegacy(t *testing.T) {
	v := BindValue("h:22:u", "pw")
	if v[:4] != "v2b:" {
		t.Fatalf("新写应 v2b: %q", v)
	}
	if got, err := UnbindValue("h:22:u", v); err != nil || got != "pw" {
		t.Fatalf("v2b 解 = %q %v", got, err)
	}
	if _, err := UnbindValue("other:22:u", v); err != ErrEndpointMismatch {
		t.Fatalf("端点不符应拒绝: %v", err)
	}
	// 旧 v2 绑定仍读
	old := "v2:" + endpointHash("h:22:u") + ":pw"
	if got, err := UnbindValue("h:22:u", old); err != nil || got != "pw" {
		t.Fatalf("旧 v2 解 = %q %v", got, err)
	}
	if _, err := UnbindValue("other:22:u", old); err != ErrEndpointMismatch {
		t.Fatalf("旧 v2 端点不符应拒绝: %v", err)
	}
	// 能区分的旧密码原文放行
	for _, pw := range []string{"v2:nothex:pw", "v2:short:pw", "plainpw", "v2b:nothex"} {
		got, err := UnbindValue("h:22:u", pw)
		if pw == "v2b:nothex" {
			if err != ErrEndpointMismatch {
				t.Errorf("%q 应拒绝", pw)
			}
			continue
		}
		if err != nil || got != pw {
			t.Errorf("旧密码 %q = %q %v", pw, got, err)
		}
	}
}
