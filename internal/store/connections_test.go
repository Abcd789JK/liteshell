package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func conn(id, name, group string) Connection {
	return Connection{ID: id, Name: name, Group: group, Host: name + ".example.com",
		Port: 22, User: "root", Auth: AuthPassword}
}

func TestSoftDeleteRestorePurge(t *testing.T) {
	cfg := &Config{Connections: []Connection{conn("1", "server-1", ""), conn("2", "server-2", "")}}
	if !cfg.SoftDelete("1") || cfg.SoftDelete("1") || cfg.SoftDelete("不存在") {
		t.Fatal("SoftDelete 返回值不对")
	}
	if !cfg.Find("1").Deleted {
		t.Fatal("软删除后应标记 Deleted")
	}
	rows := cfg.Rows(Filter{}, false, nil)
	if len(rows) != 1 || rows[0].Conn.ID != "2" {
		t.Fatalf("默认应隐藏已删除: %+v", rows)
	}
	rows = cfg.Rows(Filter{ShowDeleted: true}, false, nil)
	if len(rows) != 2 {
		t.Fatalf("勾显示已删除应都列: %+v", rows)
	}
	if !cfg.Restore("1") || cfg.Find("1").Deleted || cfg.Restore("1") {
		t.Fatal("Restore 不对")
	}
	cfg.SoftDelete("1")
	if !cfg.Delete("1") || cfg.Find("1") != nil {
		t.Fatal("彻底删除应移除")
	}
}

func TestSearchFilter(t *testing.T) {
	a := conn("1", "Server-1", "servers")
	a.Note = "示例备注"
	b := conn("2", "server-2", "lab")
	b.Host, b.User = "192.0.2.170", "admin"
	cfg := &Config{Connections: []Connection{a, b}}
	for q, want := range map[string]string{
		"server-1": "1", "示例": "1", "192.0.2": "2", "ADMIN": "2", "servers": "1", "没有": "",
	} {
		rows := cfg.Rows(Filter{Query: q}, false, nil)
		if want == "" {
			if len(rows) != 0 {
				t.Fatalf("搜索 %q 应无结果: %+v", q, rows)
			}
			continue
		}
		if len(rows) != 1 || rows[0].Conn.ID != want {
			t.Fatalf("搜索 %q 应命中 %s: %+v", q, want, rows)
		}
	}
}

func TestGroupFilterAndRows(t *testing.T) {
	cfg := &Config{
		Groups: []string{"空文件夹"},
		Connections: []Connection{
			conn("1", "b", "vps"), conn("2", "a", "vps"), conn("3", "c", ""),
		},
	}
	rows := cfg.Rows(Filter{}, false, nil)
	// 文件夹在前（vps、空文件夹按名序），子连接缩进列，未分组最后
	var kinds []string
	for _, r := range rows {
		if r.Folder {
			kinds = append(kinds, "F:"+r.Group)
		} else {
			kinds = append(kinds, r.Conn.Name)
		}
	}
	if got := strings.Join(kinds, ","); got != "F:vps,a,b,F:空文件夹,c" {
		t.Fatalf("行序不对: %s", got)
	}
	if rows[0].Count != 2 {
		t.Fatalf("文件夹计数不对: %+v", rows[0])
	}
	// 收起 vps 只剩文件夹行
	rows = cfg.Rows(Filter{}, false, map[string]bool{"vps": false})
	if len(rows) != 3 {
		t.Fatalf("收起后应 3 行: %+v", rows)
	}
	// 只看 vps / 只看未分组
	rows = cfg.Rows(Filter{GroupSet: true, Group: "vps"}, false, map[string]bool{"vps": false})
	if len(rows) != 3 || !rows[0].Folder {
		t.Fatalf("只看 vps 应文件夹行+2 连接: %+v", rows)
	}
	rows = cfg.Rows(Filter{GroupSet: true, Group: ""}, false, nil)
	if len(rows) != 1 || rows[0].Conn.Name != "c" {
		t.Fatalf("只看未分组不对: %+v", rows)
	}
	// 降序
	rows = cfg.Rows(Filter{GroupSet: true, Group: "vps"}, true, nil)
	if rows[1].Conn.Name != "b" || rows[2].Conn.Name != "a" {
		t.Fatalf("降序不对: %+v", rows)
	}
}

func TestGroupsCRUD(t *testing.T) {
	cfg := &Config{Connections: []Connection{conn("1", "server-1", "vps")}}
	if err := cfg.AddGroup("空的"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddGroup("vps"); err == nil {
		t.Fatal("重名文件夹应报错")
	}
	if err := cfg.AddGroup("  "); err == nil {
		t.Fatal("空名应报错")
	}
	if err := cfg.RenameGroup("vps", "服务器"); err != nil {
		t.Fatal(err)
	}
	if cfg.Find("1").Group != "服务器" {
		t.Fatal("改名后连接分组没跟上")
	}
	if err := cfg.RenameGroup("服务器", "空的"); err == nil {
		t.Fatal("改成已有名应报错")
	}
	if moved := cfg.DeleteGroup("服务器"); moved != 1 || cfg.Find("1").Group != "" {
		t.Fatalf("删文件夹应把连接移未分组: moved=%d group=%q", moved, cfg.Find("1").Group)
	}
	// 空文件夹存取往返
	path := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || len(got.Groups) != 1 || got.Groups[0] != "空的" {
		t.Fatalf("空文件夹没存住: %+v %v", got, err)
	}
}

func TestOldConfigCompat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	old := `{"connections":[{"id":"x1","name":"server-1","group":"vps","host":"1.2.3.4","port":22,"user":"root","auth":"password"}]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.Connections[0]
	if c.Note != "" || c.Deleted || c.KeyID != "" {
		t.Fatalf("旧配置新字段应为零值: %+v", c)
	}
	if names := cfg.GroupNames(); len(names) != 1 || names[0] != "vps" {
		t.Fatalf("旧配置分组应能列出: %v", names)
	}
}

func TestKeysAndCopyName(t *testing.T) {
	cfg := &Config{Connections: []Connection{conn("1", "server-1", ""), conn("2", "server-1 副本", "")}}
	if got := cfg.CopyName("server-1"); got != "server-1 副本 2" {
		t.Fatalf("CopyName=%q", got)
	}
	k := KeyEntry{ID: "k1", Name: "主", Path: "/tmp/id"}
	if err := cfg.AddKey(k); err != nil {
		t.Fatal(err)
	}
	if err := cfg.AddKey(KeyEntry{ID: "k2", Name: "重", Path: "/tmp/id"}); err == nil {
		t.Fatal("同路径重复登记应报错")
	}
	cfg.Connections[0].KeyID = "k1"
	if used, ok := cfg.DeleteKey("k1"); !ok || used != 1 {
		t.Fatalf("DeleteKey used=%d ok=%v", used, ok)
	}
	if _, ok := cfg.DeleteKey("k1"); ok {
		t.Fatal("重复删应返回 false")
	}
}
