package credstore

import (
	"errors"
	"testing"

	"github.com/zalando/go-keyring"
)

// 代理密码与连接密码分开存，互不覆盖。
func TestProxyPasswordSeparate(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	if err := Set("c1", "login-pw"); err != nil {
		t.Fatal(err)
	}
	if err := SetProxyPassword("c1", "proxy-pw"); err != nil {
		t.Fatal(err)
	}
	if got, err := Get("c1"); err != nil || got != "login-pw" {
		t.Fatalf("连接密码被代理密码覆盖：%q err=%v", got, err)
	}
	if got, err := GetProxyPassword("c1"); err != nil || got != "proxy-pw" {
		t.Fatalf("代理密码不对：%q err=%v", got, err)
	}
	if err := DeleteProxyPassword("c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetProxyPassword("c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删后应 ErrNotFound，得到 %v", err)
	}
	if got, err := Get("c1"); err != nil || got != "login-pw" {
		t.Fatalf("删代理密码不应动连接密码：%q err=%v", got, err)
	}
	// 没存过删也不算错。
	if err := DeleteProxyPassword("c1"); err != nil {
		t.Fatal(err)
	}
}

// 私钥口令与连接密码分开存；删除幂等；没存过取回 ErrNotFound。
func TestKeyPassphraseSeparate(t *testing.T) {
	keyring.MockInit()
	defer keyring.MockRestore()
	if _, err := Get("none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("没存过应 ErrNotFound，得到 %v", err)
	}
	if err := Set("c1", "login-pw"); err != nil {
		t.Fatal(err)
	}
	if err := SetKeyPassphrase("k1", "key-pass"); err != nil {
		t.Fatal(err)
	}
	if got, err := GetKeyPassphrase("k1"); err != nil || got != "key-pass" {
		t.Fatalf("私钥口令不对：%q err=%v", got, err)
	}
	if got, err := Get("c1"); err != nil || got != "login-pw" {
		t.Fatalf("连接密码被口令覆盖：%q err=%v", got, err)
	}
	if err := DeleteKeyPassphrase("k1"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteKeyPassphrase("k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := GetKeyPassphrase("k1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删后应 ErrNotFound，得到 %v", err)
	}
	if err := Delete("c1"); err != nil {
		t.Fatal(err)
	}
	if err := Delete("c1"); err != nil {
		t.Fatal(err)
	}
}

func TestBoundValueEndpoint(t *testing.T) {
	stored := BindValue("example.com:22:root", "pw:with:colons")
	pw, err := UnbindValue("example.com:22:root", stored)
	if err != nil || pw != "pw:with:colons" {
		t.Fatalf("同端点应解出密码: %q %v", pw, err)
	}
	if _, err := UnbindValue("other.com:22:root", stored); err != ErrEndpointMismatch {
		t.Fatalf("异端点应拒绝，got %v", err)
	}
	if pw, err := UnbindValue("any:22:root", "legacy"); err != nil || pw != "legacy" {
		t.Fatalf("旧版无前缀应照常可用: %q %v", pw, err)
	}
}
