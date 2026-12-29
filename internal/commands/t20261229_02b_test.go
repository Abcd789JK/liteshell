package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSaveTrimAndValidate(t *testing.T) {
	groups, err := Parse([]byte(`[{"name":" 运维 ","commands":[{"name":" ⚠ 清理 ","command":" rm -rf /tmp/x "}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if groups[0].Name != "运维" || groups[0].Commands[0].Name != "⚠ 清理" ||
		groups[0].Commands[0].Command != "rm -rf /tmp/x" {
		t.Fatalf("Parse 未 trim: %+v", groups)
	}
	if StripConfirm("⚠ 清理") != "清理" || StripConfirm("⚠️ 清理") != "清理" {
		t.Fatal("StripConfirm 裸⚠/⚠️ 都应去")
	}
	path := filepath.Join(t.TempDir(), "commands.json")
	in := []Group{{Name: " g ", Commands: []Command{{Name: " c ", Command: " ls "}}}}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	if in[0].Name != " g " {
		t.Fatal("Save 不应改调用方切片")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), `" g "`) {
		t.Fatalf("Save 未 trim 落盘: %s", data)
	}
	if err := Save(path, []Group{{Name: "g", Commands: []Command{{Name: "c", Command: ""}}}}); err == nil {
		t.Fatal("Save 应校验空命令")
	}
	// LoadOrCreate 不覆盖已有
	if _, err := LoadOrCreate(path); err != nil {
		t.Fatal(err)
	}
	data2, _ := os.ReadFile(path)
	if !strings.Contains(string(data2), `"ls"`) {
		t.Fatalf("LoadOrCreate 覆盖了已有文件: %s", data2)
	}
}
