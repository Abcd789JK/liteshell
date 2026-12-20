package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func compact(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

func TestUnknownFieldsPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "commands.json")
	raw := `[{"name":"常用","icon":"star","commands":[{"name":"清屏","command":"clear","hotkey":"ctrl+l"}]}]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	groups, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	groups, err = RenameGroup(groups, "常用", "日常")
	if err != nil {
		t.Fatal(err)
	}
	// 表单编辑是新建 Command，未知字段不能因此丢。
	groups, err = UpdateCommand(groups, "日常", "清屏", "日常", Command{Name: "清屏", Command: "clear -x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, groups); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var got []map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if compact(got[0]["icon"]) != `"star"` || compact(got[0]["name"]) != `"日常"` {
		t.Errorf("分类未知字段丢了: %s", data)
	}
	var cmds []map[string]json.RawMessage
	json.Unmarshal(got[0]["commands"], &cmds)
	if compact(cmds[0]["hotkey"]) != `"ctrl+l"` || compact(cmds[0]["command"]) != `"clear -x"` {
		t.Errorf("命令未知字段丢了: %s", data)
	}
}

func TestLoadBrokenBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.json")
	if err := os.WriteFile(path, []byte("{坏"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	assertOneBackup(t, dir, path, "{坏")
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	assertOneBackup(t, dir, path, "{坏") // 相同内容不重复备份
}

func TestLoadInvalidBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.json")
	raw := `[{"name":"a","commands":[]},{"name":"a","commands":[]}]`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("同名分类应报错")
	}
	assertOneBackup(t, dir, path, raw)
}

func assertOneBackup(t *testing.T, dir, path, want string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var backups []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "commands.json.broken-") {
			backups = append(backups, e.Name())
		}
	}
	if len(backups) != 1 {
		t.Fatalf("应有一份损坏备份，实际 %v", backups)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, backups[0])); string(data) != want {
		t.Errorf("备份内容不对: %s", data)
	}
	if data, _ := os.ReadFile(path); string(data) != want {
		t.Error("原文件不能被覆盖")
	}
}

func TestSaveAtomicFailureNoTmpLeft(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, sampleGroups()); err == nil {
		t.Fatal("写到目录上应报错")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("失败后留了临时文件: %s", e.Name())
		}
	}
}
