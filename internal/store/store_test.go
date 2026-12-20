package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sample() Connection {
	return Connection{
		ID: "abc123", Name: "HK", Group: "VPS", Host: "example.com",
		Port: 22, User: "root", Auth: AuthPassword,
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	cfg := &Config{Connections: []Connection{sample()}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Connections) != 1 || !reflect.DeepEqual(got.Connections[0], sample()) {
		t.Fatalf("got %+v", got.Connections)
	}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil || len(cfg.Connections) != 0 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestLoadBrokenJSONErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("坏 JSON 应报错")
	}
}

func TestConfigFileHasNoPasswordField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := &Config{Connections: []Connection{sample()}}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(data)), "password") && !strings.Contains(string(data), `"auth": "password"`) {
		t.Fatalf("配置文件不应有密码字段: %s", data)
	}
	if strings.Contains(string(data), `"password":`) {
		t.Fatalf("配置文件不应有密码字段: %s", data)
	}
}

func TestValidate(t *testing.T) {
	bad := []Connection{
		{Name: "", Host: "h", Port: 22, User: "root", Auth: AuthPassword},
		{Name: "x", Host: "", Port: 22, User: "root", Auth: AuthPassword},
		{Name: "x", Host: "h", Port: 0, User: "root", Auth: AuthPassword},
		{Name: "x", Host: "h", Port: 70000, User: "root", Auth: AuthPassword},
		{Name: "x", Host: "h", Port: 22, User: "", Auth: AuthPassword},
		{Name: "x", Host: "h", Port: 22, User: "root", Auth: "token"},
		{Name: "x", Host: "h", Port: 22, User: "root", Auth: AuthKey}, // 缺密钥路径
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Fatalf("应报错: %+v", c)
		}
	}
	if err := sample().Validate(); err != nil {
		t.Fatal(err)
	}
	key := sample()
	key.Auth, key.KeyPath = AuthKey, "/tmp/id_ed25519"
	if err := key.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertAndDelete(t *testing.T) {
	cfg := &Config{}
	a := sample()
	cfg.Upsert(a)
	a.Name = "HK2"
	cfg.Upsert(a) // 同 ID 更新，不新增
	if len(cfg.Connections) != 1 || cfg.Connections[0].Name != "HK2" {
		t.Fatalf("%+v", cfg.Connections)
	}
	b := sample()
	b.ID = "def456"
	cfg.Upsert(b)
	if len(cfg.Connections) != 2 {
		t.Fatalf("%+v", cfg.Connections)
	}
	if !cfg.Delete("abc123") || cfg.Delete("abc123") {
		t.Fatal("Delete 返回值不对")
	}
	if len(cfg.Connections) != 1 || cfg.Connections[0].ID != "def456" {
		t.Fatalf("%+v", cfg.Connections)
	}
}

func TestDialConfigAssembly(t *testing.T) {
	c := sample()
	d, err := c.DialConfig("s3cret", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Host != "example.com" || d.Port != 22 || d.User != "root" || d.Password != "s3cret" || d.Key != "" {
		t.Fatalf("%+v", d)
	}
	if _, err := c.DialConfig("", "", ""); err == nil {
		t.Fatal("密码认证没密码应报错")
	}
	c.Auth, c.KeyPath = AuthKey, "/tmp/id_ed25519"
	d, err = c.DialConfig("", c.KeyPath, "口令")
	if err != nil || d.Key != "/tmp/id_ed25519" || d.KeyPassphrase != "口令" || d.Password != "" {
		t.Fatalf("%+v err=%v", d, err)
	}
	// 登记密钥：只有 KeyID 也合法，路径解析不到要报错
	c.KeyPath, c.KeyID = "", "k1"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DialConfig("", "", ""); err == nil {
		t.Fatal("密钥路径解析不到应报错")
	}
}

func TestNewIDUnique(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id, err := NewID()
		if err != nil || id == "" || seen[id] {
			t.Fatalf("id=%q err=%v", id, err)
		}
		seen[id] = true
	}
}

func TestMigrateCopiesMissingOnly(t *testing.T) {
	oldDir, newDir := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(oldDir, "config.json"), []byte("old"), 0o600)
	os.WriteFile(filepath.Join(oldDir, "commands.json"), []byte("cmds"), 0o600)
	os.WriteFile(filepath.Join(newDir, "config.json"), []byte("new"), 0o600)
	migrate(oldDir, newDir)
	if data, _ := os.ReadFile(filepath.Join(newDir, "config.json")); string(data) != "new" {
		t.Errorf("已有文件被覆盖: %s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(newDir, "commands.json")); string(data) != "cmds" {
		t.Errorf("缺失文件没拷过来: %s", data)
	}
}

func TestWritable(t *testing.T) {
	if !writable(t.TempDir()) {
		t.Error("临时目录应可写")
	}
	if writable(filepath.Join(t.TempDir(), "不存在")) {
		t.Error("不存在的目录不该可写")
	}
}
