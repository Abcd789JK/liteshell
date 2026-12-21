package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/update"
)

// 检查更新状态流转（审核 21）：错误/限流/已最新/有新版四条路径。
func TestUpdateCheckResult(t *testing.T) {
	if st, d := updateCheckResult("0.3.3", nil, errors.New("boom")); st != "error" || !strings.Contains(d, "网络") {
		t.Errorf("普通错误 = %q %q", st, d)
	}
	if st, d := updateCheckResult("0.3.3", nil, fmt.Errorf("x: %w", update.ErrRateLimited)); st != "error" || !strings.Contains(d, "太频繁") {
		t.Errorf("限流 = %q %q", st, d)
	}
	if st, _ := updateCheckResult("0.3.3", &update.Release{Tag: "v0.3.3"}, nil); st != "latest" {
		t.Errorf("同版应 latest, got %q", st)
	}
	if st, _ := updateCheckResult("0.3.3", &update.Release{Tag: "v0.3.2"}, nil); st != "latest" {
		t.Errorf("旧版应 latest 不降级, got %q", st)
	}
	if st, _ := updateCheckResult("0.3.3", &update.Release{Tag: "v0.3.4"}, nil); st != "available" {
		t.Errorf("新版应 available, got %q", st)
	}
}

// saveForm 校验失败不写配置、成功落盘（审核 21）。
func TestSaveFormValidationAndSave(t *testing.T) {
	a := fakeApp(t)
	before := len(a.cfg.Connections)

	// 端口非数字：报错且不新增。
	a.editingID = ""
	a.fName.Set("new")
	a.fHost.Set("192.0.2.99")
	a.fPort.Set("abc")
	a.fUser.Set("root")
	a.saveForm()
	if a.formErr.Peek() == "" || len(a.cfg.Connections) != before {
		t.Fatalf("端口校验失败应报错不保存: err=%q conns=%d", a.formErr.Peek(), len(a.cfg.Connections))
	}

	// 合法新连接：保存成功、生成 ID、选中新条目、表单关闭。
	a.fPort.Set("22")
	a.fPassword.Set("")
	a.formOpen.Set(true)
	a.saveForm()
	if len(a.cfg.Connections) != before+1 {
		t.Fatalf("保存后连接数 = %d, want %d (formErr=%q)", len(a.cfg.Connections), before+1, a.formErr.Peek())
	}
	saved := a.cfg.Connections[len(a.cfg.Connections)-1]
	if saved.ID == "" || saved.Name != "new" || saved.Host != "192.0.2.99" {
		t.Errorf("保存的连接不对: %+v", saved)
	}
	if a.formOpen.Peek() {
		t.Error("保存成功应关表单")
	}
	if a.selected.Peek() != saved.ID {
		t.Errorf("应选中新连接, got %q", a.selected.Peek())
	}
}

// 配置被其他实例改过后保存被拒，不互相覆盖（审核 15）。
func TestSaveCfgRefusesExternalChange(t *testing.T) {
	a := fakeApp(t)
	if err := a.saveCfgErr(); err != nil {
		t.Fatal(err)
	}
	// 模拟另一实例改了配置文件（大小变化）。
	f, err := os.OpenFile(a.cfgPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("\n")
	f.Close()
	if err := a.saveCfgErr(); err == nil {
		t.Error("外部改过后应拒绝保存")
	}
}
