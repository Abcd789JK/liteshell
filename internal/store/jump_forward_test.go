package store

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOldConfigWithoutJumpForwards(t *testing.T) {
	old := `{"connections":[{"id":"a","name":"旧连接","host":"192.0.2.1","port":22,"user":"root","auth":"password"}]}`
	var cfg Config
	if err := json.Unmarshal([]byte(old), &cfg); err != nil {
		t.Fatal(err)
	}
	c := cfg.Connections[0]
	if c.JumpID != "" || len(c.Forwards) != 0 {
		t.Errorf("旧配置应无跳板无转发，实际 %+v", c)
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "jumpId") || strings.Contains(string(out), "forwards") {
		t.Errorf("空跳板/转发不应写出字段：%s", out)
	}
}

func TestForwardRuleValidate(t *testing.T) {
	base := Connection{Name: "x", Host: "192.0.2.1", Port: 22, User: "root", Auth: AuthPassword}
	good := base
	good.Forwards = []ForwardRule{
		{Type: ForwardLocal, ListenAddr: "127.0.0.1", ListenPort: 8080, TargetAddr: "127.0.0.1", TargetPort: 80},
		{Type: ForwardRemote, ListenPort: 9000, TargetAddr: "localhost", TargetPort: 3000},
		{Type: ForwardDynamic, ListenPort: 1080},
	}
	if err := good.Validate(); err != nil {
		t.Errorf("合法转发应通过：%v", err)
	}
	bad := []ForwardRule{
		{Type: "x", ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
		{Type: ForwardLocal, ListenPort: 0, TargetAddr: "a", TargetPort: 80},
		{Type: ForwardLocal, ListenPort: 70000, TargetAddr: "a", TargetPort: 80},
		{Type: ForwardLocal, ListenPort: 8080, TargetPort: 80},
		{Type: ForwardLocal, ListenPort: 8080, TargetAddr: "a", TargetPort: 0},
		{Type: ForwardDynamic, ListenPort: -1},
	}
	for i, r := range bad {
		c := base
		c.Forwards = []ForwardRule{r}
		if err := c.Validate(); err == nil {
			t.Errorf("坏规则 %d 应报错：%+v", i, r)
		}
	}
	// 同一监听端口两条本地规则冲突。
	c := base
	c.Forwards = []ForwardRule{
		{Type: ForwardLocal, ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
		{Type: ForwardDynamic, ListenPort: 8080},
	}
	if err := c.Validate(); err == nil {
		t.Error("监听端口重复应报错")
	}
}

func TestJumpCandidates(t *testing.T) {
	cfg := &Config{Connections: []Connection{
		{ID: "self", Name: "自己"},
		{ID: "ok", Name: "可用"},
		{ID: "gone", Name: "已删", Deleted: true},
		{ID: "nested", Name: "带跳板", JumpID: "ok"},
	}}
	got := cfg.JumpCandidates("self")
	if len(got) != 1 || got[0].ID != "ok" {
		t.Errorf("候选应只有 ok，实际 %+v", got)
	}
	if err := cfg.ValidateJump("self", "nested"); err == nil {
		t.Error("跳板自身带跳板应拒绝")
	}
	if err := cfg.ValidateJump("self", "self"); err == nil {
		t.Error("不能拿自己作跳板")
	}
	if err := cfg.ValidateJump("self", "missing"); err == nil {
		t.Error("跳板不存在应报错")
	}
	if err := cfg.ValidateJump("self", "gone"); err == nil {
		t.Error("跳板已删除应报错")
	}
	if err := cfg.ValidateJump("self", ""); err != nil {
		t.Errorf("不用跳板应通过：%v", err)
	}
	if err := cfg.ValidateJump("self", "ok"); err != nil {
		t.Errorf("合法跳板应通过：%v", err)
	}
}

func TestForwardDisabledRoundtrip(t *testing.T) {
	// 旧配置无 disabled 字段 = 启用；写回时启用不写字段。
	old := `{"connections":[{"id":"a","name":"x","host":"192.0.2.1","port":22,"user":"root","auth":"password","forwards":[{"type":"local","listenPort":8080,"targetAddr":"127.0.0.1","targetPort":80}]}]}`
	var cfg Config
	if err := json.Unmarshal([]byte(old), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Connections[0].Forwards[0].Disabled {
		t.Error("旧配置规则应为启用")
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "disabled") {
		t.Errorf("启用规则不应写 disabled：%s", out)
	}
	// 禁用落盘往返，DialConfig 带上。
	cfg.Connections[0].Forwards[0].Disabled = true
	out, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"disabled":true`) {
		t.Errorf("禁用应写 disabled:true：%s", out)
	}
	var back Config
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if !back.Connections[0].Forwards[0].Disabled {
		t.Error("禁用往返后应仍禁用")
	}
	d, err := back.Connections[0].DialConfig("pw", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Forwards) != 1 || !d.Forwards[0].Disabled {
		t.Errorf("DialConfig 应带 Disabled，实际 %+v", d.Forwards)
	}
	// 同监听端口一启用一禁用不算冲突；两条启用才冲突。
	c := Connection{Name: "x", Host: "192.0.2.1", Port: 22, User: "root", Auth: AuthPassword,
		Forwards: []ForwardRule{
			{Type: ForwardLocal, ListenPort: 8080, TargetAddr: "a", TargetPort: 80},
			{Type: ForwardLocal, ListenPort: 8080, TargetAddr: "b", TargetPort: 81, Disabled: true},
		}}
	if err := c.Validate(); err != nil {
		t.Errorf("一启用一禁用同端口应通过：%v", err)
	}
}
