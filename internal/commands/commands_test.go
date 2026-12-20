package commands

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultEmpty(t *testing.T) {
	groups := Default()
	total := 0
	for _, g := range groups {
		for _, c := range g.Commands {
			if c.Name == "" || c.Command == "" {
				t.Errorf("空条目: %+v", c)
			}
			total++
		}
	}
	if total != 0 {
		t.Errorf("默认应一条不带, got %d", total)
	}
}

func TestNeedsConfirm(t *testing.T) {
	if !NeedsConfirm("⚠️删除文件") {
		t.Error("带 ⚠️ 的应确认")
	}
	if NeedsConfirm("清屏") {
		t.Error("普通命令不该确认")
	}
}

func TestLoadOrCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "commands.json")
	groups, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 0 {
		t.Fatalf("首次应写入空模板, got %d", len(groups))
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("文件没写出来:", err)
	}
	// 改文件后再读，应读到改后的。
	custom := []Group{{Name: "我的", Commands: []Command{{Name: "hi", Command: "echo hi"}}}}
	if err := Save(path, custom); err != nil {
		t.Fatal(err)
	}
	groups, err = LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Commands[0].Command != "echo hi" {
		t.Errorf("应读到用户改的: %+v", groups)
	}
}

func TestLoadBadJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "commands.json")
	if err := os.WriteFile(path, []byte("{坏"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Error("坏 JSON 应报错，不覆盖")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{坏" {
		t.Error("坏文件被覆盖了")
	}
}

func sampleGroups() []Group {
	return []Group{
		{Name: "常用", Commands: []Command{{Name: "清屏", Command: "clear"}}},
		{Name: "系统", Commands: []Command{{Name: "⚠️ 重启", Command: "reboot"}}},
	}
}

func TestGroupOps(t *testing.T) {
	g := sampleGroups()
	out, err := AddGroup(g, "Docker")
	if err != nil || len(out) != 3 || len(g) != 2 {
		t.Fatalf("AddGroup = %v, %v（原切片不该被改）", out, err)
	}
	if _, err := AddGroup(g, "常用"); err == nil {
		t.Error("同名分类应报错")
	}
	if _, err := AddGroup(g, "  "); err == nil {
		t.Error("空分类名应报错")
	}
	out, err = RenameGroup(g, "常用", "日常")
	if err != nil || out[0].Name != "日常" || out[0].Commands[0].Name != "清屏" {
		t.Errorf("RenameGroup = %v, %v", out, err)
	}
	if _, err := RenameGroup(g, "常用", "系统"); err == nil {
		t.Error("改成已有分类名应报错")
	}
	out, err = DeleteGroup(g, "系统")
	if err != nil || len(out) != 1 {
		t.Errorf("DeleteGroup = %v, %v", out, err)
	}
	if _, err := DeleteGroup(g, "不存在"); err == nil {
		t.Error("删不存在的分类应报错")
	}
}

func TestCommandOps(t *testing.T) {
	g := sampleGroups()
	out, err := AddCommand(g, "常用", Command{Name: "磁盘", Command: "df -h"})
	if err != nil || len(out[0].Commands) != 2 {
		t.Fatalf("AddCommand = %v, %v", out, err)
	}
	// 分类不存在自动建
	out, err = AddCommand(g, "新类", Command{Name: "hi", Command: "echo hi"})
	if err != nil || len(out) != 3 || out[2].Commands[0].Name != "hi" {
		t.Errorf("AddCommand 新分类 = %v, %v", out, err)
	}
	if _, err := AddCommand(g, "常用", Command{Name: "清屏", Command: "x"}); err == nil {
		t.Error("同分类同名应报错")
	}
	if _, err := AddCommand(g, "常用", Command{Name: "", Command: "x"}); err == nil {
		t.Error("空名称应报错")
	}
	if _, err := AddCommand(g, "常用", Command{Name: "x", Command: " "}); err == nil {
		t.Error("空命令应报错")
	}
	// 编辑并移到别的分类
	out, err = UpdateCommand(g, "常用", "清屏", "系统", Command{Name: "清屏2", Command: "clear;ls"})
	if err != nil || len(out[0].Commands) != 0 || len(out[1].Commands) != 2 {
		t.Errorf("UpdateCommand 移动 = %v, %v", out, err)
	}
	// 编辑时与自己同名不算冲突
	if _, err := UpdateCommand(g, "常用", "清屏", "常用", Command{Name: "清屏", Command: "clear -x"}); err != nil {
		t.Errorf("同名编辑自己应通过: %v", err)
	}
	if _, err := UpdateCommand(g, "常用", "不存在", "常用", Command{Name: "x", Command: "y"}); err == nil {
		t.Error("编辑不存在的命令应报错")
	}
	out, err = DeleteCommand(g, "系统", "⚠️ 重启")
	if err != nil || len(out[1].Commands) != 0 {
		t.Errorf("DeleteCommand = %v, %v", out, err)
	}
}

func TestConfirmName(t *testing.T) {
	if got := SetConfirm("重启", true); !NeedsConfirm(got) {
		t.Errorf("SetConfirm true = %q", got)
	}
	if got := SetConfirm("⚠️ 重启", false); NeedsConfirm(got) || got != "重启" {
		t.Errorf("SetConfirm false = %q", got)
	}
	if got := SetConfirm("⚠️ 重启", true); got != "⚠️ 重启" {
		t.Errorf("已有标记不重复加 = %q", got)
	}
	if got := StripConfirm("⚠️重启"); got != "重启" {
		t.Errorf("StripConfirm = %q", got)
	}
}

func TestParseAndValidate(t *testing.T) {
	groups, err := Parse([]byte(`[{"name":"常用","commands":[{"name":"清屏","command":"clear"}]}]`))
	if err != nil || len(groups) != 1 || groups[0].Commands[0].Name != "清屏" {
		t.Fatalf("parse = %+v err=%v", groups, err)
	}
	if _, err := Parse([]byte("{坏")); err == nil {
		t.Error("坏 JSON 应报错")
	}
	if _, err := Parse([]byte(`[{"name":"","commands":[]}]`)); err == nil {
		t.Error("空分类名应报错")
	}
	if _, err := Parse([]byte(`[{"name":"a","commands":[]},{"name":"a","commands":[]}]`)); err == nil {
		t.Error("同名分类应报错")
	}
	if _, err := Parse([]byte(`[{"name":"a","commands":[{"name":"x","command":""}]}]`)); err == nil {
		t.Error("空命令应报错")
	}
	if _, err := Parse([]byte(`[{"name":"a","commands":[{"name":"x","command":"1"},{"name":"x","command":"2"}]}]`)); err == nil {
		t.Error("同分类同名命令应报错")
	}
	if _, err := Parse([]byte(`[]`)); err != nil {
		t.Errorf("空数组应合法: %v", err)
	}
}
