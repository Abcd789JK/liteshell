package main

import (
	"path/filepath"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/commands"
	"github.com/egoist/mygo/ui"
)

// newCmdApp 造一个只带命令相关信号的 app，命令文件落在临时目录。
func newCmdApp(t *testing.T, groups []commands.Group) *app {
	t.Helper()
	return &app{
		cmdPath:       filepath.Join(t.TempDir(), "commands.json"),
		cmdGroupsSig:  ui.NewSignalFunc(groups, nil),
		cmdGroupNames: ui.NewSignalFunc[[]string](nil, nil),
		cmdSelGroup:   ui.NewSignal(""),
	}
}

func groupCmdNames(groups []commands.Group, group string) []string {
	for _, g := range groups {
		if g.Name == group {
			names := []string{}
			for _, c := range g.Commands {
				names = append(names, c.Name)
			}
			return names
		}
	}
	return nil
}

func TestDuplicateCommandNaming(t *testing.T) {
	a := newCmdApp(t, []commands.Group{
		{Name: "常用", Commands: []commands.Command{
			{Name: "磁盘占用", Command: "df -h"},
			{Name: "⚠️ 重启服务", Command: "systemctl restart x"},
		}},
	})
	a.duplicateCommand("常用", commands.Command{Name: "磁盘占用", Command: "df -h"})
	a.duplicateCommand("常用", commands.Command{Name: "磁盘占用", Command: "df -h"})
	a.duplicateCommand("常用", commands.Command{Name: "⚠️ 重启服务", Command: "systemctl restart x"})

	groups := a.cmdGroupsSig.Peek()
	want := []string{"磁盘占用", "⚠️ 重启服务", "磁盘占用 副本", "磁盘占用 副本 2", "⚠️ 重启服务 副本"}
	got := groupCmdNames(groups, "常用")
	if len(got) != len(want) {
		t.Fatalf("命令数 %d，期望 %d：%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 条 %q，期望 %q", i, got[i], want[i])
		}
	}
	// 副本内容与危险确认标记照抄。
	for _, c := range groups[0].Commands {
		if c.Name == "⚠️ 重启服务 副本" && c.Command != "systemctl restart x" {
			t.Errorf("危险命令副本内容 %q", c.Command)
		}
		if c.Name == "磁盘占用 副本" && c.Command != "df -h" {
			t.Errorf("副本内容 %q", c.Command)
		}
	}
}

func TestMoveCommandToGroup(t *testing.T) {
	a := newCmdApp(t, []commands.Group{
		{Name: "常用", Commands: []commands.Command{{Name: "磁盘占用", Command: "df -h"}}},
		{Name: "Docker", Commands: []commands.Command{{Name: "看容器", Command: "docker ps"}}},
	})
	a.moveCommand("常用", commands.Command{Name: "磁盘占用", Command: "df -h"}, "Docker")

	groups := a.cmdGroupsSig.Peek()
	if got := groupCmdNames(groups, "常用"); len(got) != 0 {
		t.Errorf("常用里还剩 %v", got)
	}
	got := groupCmdNames(groups, "Docker")
	if len(got) != 2 || got[1] != "磁盘占用" {
		t.Errorf("Docker 里是 %v", got)
	}
}

func TestDuplicateAndMovePersist(t *testing.T) {
	a := newCmdApp(t, []commands.Group{
		{Name: "常用", Commands: []commands.Command{{Name: "磁盘占用", Command: "df -h"}}},
		{Name: "Docker", Commands: []commands.Command{}},
	})
	a.duplicateCommand("常用", commands.Command{Name: "磁盘占用", Command: "df -h"})
	a.moveCommand("常用", commands.Command{Name: "磁盘占用 副本", Command: "df -h"}, "Docker")

	loaded, err := commands.LoadOrCreate(a.cmdPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := groupCmdNames(loaded, "常用"); len(got) != 1 || got[0] != "磁盘占用" {
		t.Errorf("落盘后常用里是 %v", got)
	}
	if got := groupCmdNames(loaded, "Docker"); len(got) != 1 || got[0] != "磁盘占用 副本" {
		t.Errorf("落盘后 Docker 里是 %v", got)
	}
}
