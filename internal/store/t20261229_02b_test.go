package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveBaselineAbsentAndDeleted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg, err := Load(path) // 不存在，记录基线
	if err != nil {
		t.Fatal(err)
	}
	// 别人先建了文件
	other := &Config{Connections: []Connection{{ID: "a1", Name: "x", Host: "h", Port: 22, User: "u", Auth: AuthPassword}}}
	if err := other.Save(path); err != nil {
		t.Fatal(err)
	}
	cfg.Connections = append(cfg.Connections, Connection{ID: "b2", Name: "y", Host: "h", Port: 22, User: "u", Auth: AuthPassword})
	if err := cfg.Save(path); err == nil {
		t.Fatal("基线不存在、别人已建文件时应拒绝覆盖")
	}
	// 基线存在后被删，拒绝重建
	cfg2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	if err := cfg2.Save(path); err == nil {
		t.Fatal("文件被删后应拒绝悄悄重建")
	}
}

func TestSaveValidateIDsAndGroupNormalize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	bad := &Config{Connections: []Connection{{ID: "a:b"}, {ID: "a:b"}}}
	if err := bad.Save(path); err == nil {
		t.Fatal("Save 应校验 ID")
	}
	cfg := &Config{
		Groups:      []string{" 生产 ", "生产", "", "  "},
		Connections: []Connection{{ID: "a1", Name: "x", Group: " 生产 ", Host: "h", Port: 22, User: "u", Auth: AuthPassword}},
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Groups) != 1 || cfg.Groups[0] != "生产" || cfg.Connections[0].Group != "生产" {
		t.Fatalf("分组未规范化: %+v", cfg)
	}
	rows := cfg.Rows(Filter{}, nil)
	if len(rows) != 2 || !rows[0].Folder || rows[0].Count != 1 {
		t.Fatalf("Rows = %+v", rows)
	}
	// 未规范化入参 Rows 也对齐
	cfg.Connections[0].Group = " 生产 "
	if rows := cfg.Rows(Filter{GroupSet: true, Group: "生产"}, nil); len(rows) != 2 {
		t.Fatalf("Rows trim 对齐失败: %+v", rows)
	}
}

func TestForwardConflictNormalize(t *testing.T) {
	mk := func(rules ...ForwardRule) Connection {
		return Connection{Name: "x", Host: "h", Port: 22, User: "u", Auth: AuthPassword, Forwards: rules}
	}
	conflicts := []Connection{
		mk(ForwardRule{Type: ForwardLocal, ListenAddr: "localhost", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
			ForwardRule{Type: ForwardDynamic, ListenAddr: "127.0.0.1", ListenPort: 8080}),
		mk(ForwardRule{Type: ForwardLocal, ListenAddr: "0.0.0.0", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
			ForwardRule{Type: ForwardLocal, ListenAddr: "192.168.1.5", ListenPort: 8080, TargetAddr: "a", TargetPort: 80}),
		mk(ForwardRule{Type: ForwardLocal, ListenAddr: "::1", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
			ForwardRule{Type: ForwardLocal, ListenAddr: "", ListenPort: 8080, TargetAddr: "a", TargetPort: 80}),
		mk(ForwardRule{Type: ForwardLocal, ListenAddr: "::", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
			ForwardRule{Type: ForwardDynamic, ListenAddr: "[::1]", ListenPort: 8080}),
	}
	for i, c := range conflicts {
		if err := c.Validate(); err == nil {
			t.Errorf("case %d 应冲突", i)
		}
	}
	// local 与 remote 同端口不冲突；禁用不冲突
	ok := mk(
		ForwardRule{Type: ForwardLocal, ListenAddr: "0.0.0.0", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
		ForwardRule{Type: ForwardRemote, ListenAddr: "0.0.0.0", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
		ForwardRule{Type: ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: 8080, TargetAddr: "a", TargetPort: 80, Disabled: true},
	)
	if err := ok.Validate(); err != nil {
		t.Errorf("不应冲突: %v", err)
	}
}

func TestSensitiveContainsStripOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"connections":[{"id":"a1","name":"x","host":"h","port":22,"user":"u","auth":"password","myPassword":"leak","keepMe":1}]}`), 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "leak") || !strings.Contains(string(data), "keepMe") {
		t.Fatalf("敏感变体名未剥或误删: %s", data)
	}
}
