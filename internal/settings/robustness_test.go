package settings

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
	path := filepath.Join(t.TempDir(), "settings.json")
	raw := `{"theme":"dark","futureTop":[1,2],"window":{"width":1000,"height":700,"futureWin":true}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Theme = ThemeLight
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if compact(got["futureTop"]) != "[1,2]" || compact(got["theme"]) != `"light"` {
		t.Errorf("顶层未知字段丢了: %s", data)
	}
	var win map[string]json.RawMessage
	json.Unmarshal(got["window"], &win)
	if compact(win["futureWin"]) != "true" {
		t.Errorf("window 未知字段丢了: %s", data)
	}
}

func TestLoadBrokenBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("{坏了"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	if s.Theme != Default().Theme {
		t.Error("坏文件应回默认")
	}
	entries, _ := os.ReadDir(dir)
	var backups []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "settings.json.broken-") {
			backups = append(backups, e.Name())
		}
	}
	if len(backups) != 1 {
		t.Fatalf("应有一份损坏备份，实际 %v", backups)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, backups[0])); string(data) != "{坏了" {
		t.Errorf("备份内容不对: %s", data)
	}
	if !strings.Contains(err.Error(), backups[0]) {
		t.Errorf("错误里应带备份文件名: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{坏了" {
		t.Error("原文件不能被覆盖")
	}
	if _, err := Load(path); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	entries, _ = os.ReadDir(dir)
	count := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "settings.json.broken-") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("相同内容不应重复备份，实际 %d 份", count)
	}
}

func TestSaveAtomicFailureNoTmpLeft(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Default().Save(path); err == nil {
		t.Fatal("写到目录上应报错")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("失败后留了临时文件: %s", e.Name())
		}
	}
}
