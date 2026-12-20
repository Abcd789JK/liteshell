package main

import (
	"testing"

	"github.com/zalando/go-keyring"
)

// 保存连接失败回滚：旧密码恢复原样，不能把新密码留给旧主机。
func TestCredTxnRollbackRestoresOld(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	if err := keyring.Set("LiteShell", "c1", "old-pw"); err != nil {
		t.Fatal(err)
	}
	txn := beginCredTxn("c1")
	if err := keyring.Set("LiteShell", "c1", "new-pw"); err != nil {
		t.Fatal(err)
	}
	txn.rollback()
	got, err := keyring.Get("LiteShell", "c1")
	if err != nil || got != "old-pw" {
		t.Fatalf("回滚后应是旧密码，得到 %q err=%v", got, err)
	}
}

// 新建连接保存失败：刚写的密码条目删掉，不留孤儿。
func TestCredTxnRollbackDeletesNew(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	txn := beginCredTxn("c2")
	if err := keyring.Set("LiteShell", "c2", "pw"); err != nil {
		t.Fatal(err)
	}
	txn.rollback()
	if _, err := keyring.Get("LiteShell", "c2"); err == nil {
		t.Fatal("回滚后不应残留密码条目")
	}
}
