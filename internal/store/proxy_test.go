package store

import (
	"encoding/json"
	"strings"
	"testing"
)

// 代理字段进 config.json 往返不丢，代理密码不进文件。
func TestProxyFieldsRoundTrip(t *testing.T) {
	c := sample()
	c.ProxyType, c.ProxyHost, c.ProxyPort, c.ProxyUser = "socks5", "127.0.0.1", 7890, "pu"
	data, err := json.Marshal(Config{Connections: []Connection{c}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"proxyType":"socks5"`) ||
		!strings.Contains(string(data), `"proxyHost":"127.0.0.1"`) {
		t.Fatalf("代理字段没写进 JSON：%s", data)
	}
	var back Config
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	got := back.Connections[0]
	if got.ProxyType != "socks5" || got.ProxyHost != "127.0.0.1" || got.ProxyPort != 7890 || got.ProxyUser != "pu" {
		t.Fatalf("往返后代理字段不对：%+v", got)
	}
	// 手写进文件的 proxyPassword 是敏感字段，写回时要剥掉。
	raw := []byte(`{"connections":[{"id":"x","name":"n","host":"h","port":22,"user":"root","auth":"password","proxyPassword":"secret"}]}`)
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "secret") {
		t.Fatalf("proxyPassword 不应回写：%s", out)
	}
}

func TestProxyValidate(t *testing.T) {
	c := sample()
	c.ProxyType = "socks5"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "代理地址") {
		t.Fatalf("选了代理没填地址应报错，得到 %v", err)
	}
	c.ProxyHost = "127.0.0.1"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "代理端口") {
		t.Fatalf("代理端口没填应报错，得到 %v", err)
	}
	c.ProxyPort = 70000
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "代理端口") {
		t.Fatalf("代理端口越界应报错，得到 %v", err)
	}
	c.ProxyPort = 7890
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.ProxyType = "socks4"
	if err := c.Validate(); err == nil {
		t.Fatal("不支持的代理类型应报错")
	}
	c.ProxyType = ""
	c.ProxyHost, c.ProxyPort = "", 0
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

// DialConfig 带上代理参数与代理密码。
func TestDialConfigProxy(t *testing.T) {
	c := sample()
	c.ProxyType, c.ProxyHost, c.ProxyPort, c.ProxyUser = "http", "127.0.0.1", 8080, "pu"
	d, err := c.DialConfig("s3cret", "", "", "pp")
	if err != nil {
		t.Fatal(err)
	}
	if d.Proxy == nil || d.Proxy.Type != "http" || d.Proxy.Host != "127.0.0.1" ||
		d.Proxy.Port != 8080 || d.Proxy.User != "pu" || d.Proxy.Password != "pp" {
		t.Fatalf("拨号参数代理不对：%+v", d.Proxy)
	}
	c.ProxyType = ""
	d, err = c.DialConfig("s3cret", "", "", "")
	if err != nil || d.Proxy != nil {
		t.Fatalf("不使用代理时 Proxy 应为 nil：%+v err=%v", d.Proxy, err)
	}
}
