package main

import "testing"

// 没装 VS Code 菜单不显示，检测结果走缓存不反复扫。
func TestHasVSCodeCache(t *testing.T) {
	old := findCodeFunc
	defer func() { findCodeFunc = old; codeCached = false }()
	calls := 0
	findCodeFunc = func() string { calls++; return "" }
	codeCached = false
	if hasVSCode() || hasVSCode() {
		t.Fatal("没装不该显示")
	}
	if calls != 1 {
		t.Fatalf("缓存没生效，扫了 %d 次", calls)
	}
	findCodeFunc = func() string { return "/usr/bin/code" }
	codeCached = false
	if !hasVSCode() {
		t.Fatal("装了应该显示")
	}
}
