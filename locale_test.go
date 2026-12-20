package main

import (
	"testing"

	"github.com/egoist/mygo"
)

// 应用声明为中文后，框架语言必须是 zh-Hans，
// 终端/编辑器右键菜单等框架文案才显示中文。
// 只 SetLocale 不声明语言会被回退成英文（0.1.13 修的 bug）。
func TestAppLocaleChinese(t *testing.T) {
	mygo.App.SetLanguages("zh-Hans")
	mygo.App.SetLocale("zh-Hans")
	if got := mygo.App.Locale(); got != "zh-Hans" {
		t.Fatalf("App.Locale() = %q, want zh-Hans", got)
	}
}
