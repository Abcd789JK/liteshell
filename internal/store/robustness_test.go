package store

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// compact 把 JSON 原文压成一行比对。
func compact(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

// brokenBackups 列出目录里的损坏备份文件。
func brokenBackups(t *testing.T, dir, base string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base+".broken-") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func TestUnknownFieldsPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"version":9,"futureTop":{"x":1},
		"connections":[{"id":"a1","name":"server-1","host":"h","port":22,"user":"root","auth":"password","jumpHost":"bastion","sortOrder":3}],
		"keys":[{"id":"k1","name":"主","path":"/tmp/id","addedAt":"2027-01-01"}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// 表单保存是新建 Connection 再 Upsert，未知字段不能因此丢。
	c := cfg.Connections[0]
	cfg.Upsert(Connection{ID: c.ID, Name: "hk2", Host: c.Host, Port: c.Port, User: c.User, Auth: c.Auth})
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if compact(got["version"]) != "9" || compact(got["futureTop"]) != `{"x":1}` {
		t.Errorf("顶层未知字段丢了: %s", data)
	}
	var conns []map[string]json.RawMessage
	json.Unmarshal(got["connections"], &conns)
	if compact(conns[0]["jumpHost"]) != `"bastion"` || compact(conns[0]["sortOrder"]) != "3" ||
		compact(conns[0]["name"]) != `"hk2"` {
		t.Errorf("连接未知字段丢了: %s", data)
	}
	var keys []map[string]json.RawMessage
	json.Unmarshal(got["keys"], &keys)
	if compact(keys[0]["addedAt"]) != `"2027-01-01"` {
		t.Errorf("密钥条目未知字段丢了: %s", data)
	}
}

func TestUnknownPasswordFieldNotPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"password":"hunter2","connections":[{"id":"a1","name":"server-1","host":"h","port":22,"user":"root","auth":"password","password":"hunter2","future":1}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "hunter2") || strings.Contains(string(data), `"password":`) {
		t.Errorf("密码字段不能回写进配置文件: %s", data)
	}
	if !strings.Contains(string(data), `"future": 1`) {
		t.Errorf("普通未知字段应保留: %s", data)
	}
}

func TestLoadBrokenBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	backups := brokenBackups(t, dir, "config.json")
	if len(backups) != 1 {
		t.Fatalf("应有一份损坏备份，实际 %v", backups)
	}
	if data, _ := os.ReadFile(backups[0]); string(data) != "{oops" {
		t.Errorf("备份内容不对: %s", data)
	}
	if !strings.Contains(err.Error(), filepath.Base(backups[0])) {
		t.Errorf("错误里应带备份文件名: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{oops" {
		t.Error("原文件不能被动")
	}
	// 同一份坏文件反复启动不堆备份。
	if _, err := Load(path); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
	if backups := brokenBackups(t, dir, "config.json"); len(backups) != 1 {
		t.Errorf("相同内容不应重复备份: %v", backups)
	}
}

func TestSaveAtomicFailureKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.Mkdir(path, 0o700); err != nil { // 目标是目录，rename 必然失败
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Connections: []Connection{sample()}}
	if err := cfg.Save(path); err == nil {
		t.Fatal("写到目录上应报错")
	}
	if _, err := os.Stat(filepath.Join(path, "keep")); err != nil {
		t.Error("原文件（目录）被破坏了:", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("失败后留了临时文件: %s", e.Name())
		}
	}
}

func TestSaveIgnoresStaleTmpAndPerms(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path+".tmp", []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Connections: []Connection{sample()}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || len(got.Connections) != 1 {
		t.Fatalf("保存结果不对: %+v %v", got, err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("权限应 0600，实际 %v", info.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("成功后留了临时文件: %s", e.Name())
		}
	}
}
