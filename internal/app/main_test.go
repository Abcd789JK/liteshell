package app

import (
	"strings"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/store"

	"github.com/zalando/go-keyring"
)

// 保存连接失败回滚：旧密码恢复原样，不能把新密码留给旧主机。
func TestCredTxnRollbackRestoresOld(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	if err := keyring.Set("LiteShell", "c1", "old-pw"); err != nil {
		t.Fatal(err)
	}
	txn, err := beginCredTxn("c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("LiteShell", "c1", "new-pw"); err != nil {
		t.Fatal(err)
	}
	if err := txn.rollback(); err != nil {
		t.Fatal(err)
	}
	got, err := keyring.Get("LiteShell", "c1")
	if err != nil || got != "old-pw" {
		t.Fatalf("回滚后应是旧密码，得到 %q err=%v", got, err)
	}
}

// 新建连接保存失败：刚写的密码条目删掉，不留孤儿。
func TestCredTxnRollbackDeletesNew(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	txn, err := beginCredTxn("c2")
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("LiteShell", "c2", "pw"); err != nil {
		t.Fatal(err)
	}
	if err := txn.rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get("LiteShell", "c2"); err == nil {
		t.Fatal("回滚后不应残留密码条目")
	}
}

// 代理密码回滚：保存失败恢复旧代理密码，不动连接密码。
func TestProxyCredTxnRollback(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	if err := keyring.Set("LiteShell", "c1", "login-pw"); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("LiteShell", "c1:proxy", "old-proxy"); err != nil {
		t.Fatal(err)
	}
	txn, err := beginProxyCredTxn("c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set("LiteShell", "c1:proxy", "new-proxy"); err != nil {
		t.Fatal(err)
	}
	if err := txn.rollback(); err != nil {
		t.Fatal(err)
	}
	if got, err := keyring.Get("LiteShell", "c1:proxy"); err != nil || got != "old-proxy" {
		t.Fatalf("回滚后代理密码应是旧的，得到 %q err=%v", got, err)
	}
	if got, err := keyring.Get("LiteShell", "c1"); err != nil || got != "login-pw" {
		t.Fatalf("连接密码不应被动：%q err=%v", got, err)
	}
}

// 复制连接照抄代理设置，但代理密码不复制（按新 ID 存，自己填）。
func TestDuplicateKeepsProxySettingsNotPassword(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	a := fakeApp(t)
	c := a.cfg.Connections[2] // 密钥登录，复制不开表单
	c.ProxyType, c.ProxyHost, c.ProxyPort, c.ProxyUser = "socks5", "127.0.0.1", 7890, "pu"
	a.cfg.Connections[2] = c
	if err := keyring.Set("LiteShell", c.ID+":proxy", "pp"); err != nil {
		t.Fatal(err)
	}
	a.duplicateConn(c)
	var dupID string
	for _, conn := range a.cfg.Connections {
		if conn.ID != c.ID && conn.ProxyType == "socks5" {
			dupID = conn.ID
			if conn.ProxyHost != "127.0.0.1" || conn.ProxyPort != 7890 || conn.ProxyUser != "pu" {
				t.Fatalf("副本代理设置没照抄：%+v", conn)
			}
		}
	}
	if dupID == "" {
		t.Fatal("没找到副本")
	}
	if _, err := keyring.Get("LiteShell", dupID+":proxy"); err == nil {
		t.Fatal("副本不应带代理密码")
	}
	if got, err := keyring.Get("LiteShell", c.ID+":proxy"); err != nil || got != "pp" {
		t.Fatalf("原连接代理密码不应被动：%q err=%v", got, err)
	}
}

// 备注两行输入存回单行：换行压成空格，列表显示不乱。
func TestNormalizeNote(t *testing.T) {
	if got := normalizeNote("  第一行\n第二行  "); got != "第一行 第二行" {
		t.Fatalf("normalizeNote = %q", got)
	}
	if got := normalizeNote(""); got != "" {
		t.Fatalf("空备注应保持空，得到 %q", got)
	}
}

// 代理设了用户名却没存密码：自动重连不拿空密码硬连，明确报错；
// 匿名代理照常，已保存的代理密码照常带上。
func TestResolveOneProxyPasswordMissing(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	a := &app{}
	snap := &store.Config{}
	c := store.Connection{
		ID: "c1", Name: "测试", Host: "example.com", Port: 22, User: "u",
		Auth: store.AuthKey, KeyPath: "/tmp/id",
		ProxyType: "socks5", ProxyHost: "127.0.0.1", ProxyPort: 7890, ProxyUser: "pu",
	}
	if _, _, err := a.resolveOne(snap, c, false); err == nil || !strings.Contains(err.Error(), "代理密码") {
		t.Fatalf("没存代理密码应报错，得到 %v", err)
	}
	anon := c
	anon.ProxyUser = ""
	dial, _, err := a.resolveOne(snap, anon, false)
	if err != nil || dial.Proxy == nil || dial.Proxy.Password != "" {
		t.Fatalf("匿名代理应照常组装：%+v %v", dial.Proxy, err)
	}
	if err := keyring.Set("LiteShell", "c1:proxy", "pp"); err != nil {
		t.Fatal(err)
	}
	dial, _, err = a.resolveOne(snap, c, false)
	if err != nil || dial.Proxy == nil || dial.Proxy.Password != "pp" {
		t.Fatalf("已保存代理密码应带上：%+v %v", dial.Proxy, err)
	}
}
