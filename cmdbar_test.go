package main

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestRecentHistory 历史列表最新在前、去重、封顶 15。
func TestRecentHistory(t *testing.T) {
	got := recentHistory([]string{"ls", "pwd", "ls", "df -h", "pwd"}, 15)
	want := []string{"ls", "pwd", "df -h"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("去重顺序不对: %v", got)
	}
	many := make([]string, 30)
	for i := range many {
		many[i] = fmt.Sprintf("cmd%d", i)
	}
	if got := recentHistory(many, 15); len(got) != 15 || got[0] != "cmd0" || got[14] != "cmd14" {
		t.Fatalf("封顶不对: %v", got)
	}
	if got := recentHistory(nil, 15); len(got) != 0 {
		t.Fatalf("空历史应为空: %v", got)
	}
}

// TestPickHistory 选中只填入并关列表，不发送、不弹补全。
func TestPickHistory(t *testing.T) {
	a := &app{
		cmdInput:    ui.NewSignal("old"),
		cmdSuggest:  ui.NewSignalFunc[[]string]([]string{"old x"}, nil),
		cmdHistOpen: ui.NewSignal(true),
	}
	a.pickHistory("systemctl restart nginx")
	if a.cmdInput.Peek() != "systemctl restart nginx" {
		t.Fatalf("没填入: %q", a.cmdInput.Peek())
	}
	if a.cmdHistOpen.Peek() {
		t.Fatal("列表没关")
	}
	if len(a.cmdSuggest.Peek()) != 0 {
		t.Fatal("补全不该弹")
	}
}
