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

func TestMovePersist(t *testing.T) {
	a := newCmdApp(t, []commands.Group{
		{Name: "常用", Commands: []commands.Command{{Name: "磁盘占用", Command: "df -h"}}},
		{Name: "Docker", Commands: []commands.Command{}},
	})
	a.moveCommand("常用", commands.Command{Name: "磁盘占用", Command: "df -h"}, "Docker")

	loaded, err := commands.LoadOrCreate(a.cmdPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := groupCmdNames(loaded, "常用"); len(got) != 0 {
		t.Errorf("落盘后常用里是 %v", got)
	}
	if got := groupCmdNames(loaded, "Docker"); len(got) != 1 || got[0] != "磁盘占用" {
		t.Errorf("落盘后 Docker 里是 %v", got)
	}
}
