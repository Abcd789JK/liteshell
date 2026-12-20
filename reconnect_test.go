package main

import (
	"errors"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo/ui"
)

// fakeExitedTab 造一个已断开的假标签（假会话只占位，不真拨号）。
func fakeExitedTab() *tab {
	return &tab{id: "t1", connID: "c1", title: "server-1",
		sess: &sshconn.Session{}, exited: ui.NewSignal(true), sessionGen: 1}
}

func TestReconnectBannerText(t *testing.T) {
	cases := []struct {
		reconnecting bool
		attempt      int
		errText      string
		want         string
	}{
		{false, 0, "", "连接已断开"},
		{true, 0, "", "连接已断开，正在重新连接…"},
		{false, 2, "", "连接已断开，正在自动重连（第 2 次）"},
		{true, 3, "", "连接已断开，正在自动重连（第 3 次）"},
		{false, 0, "对方拒绝连接", "连接已断开，重连失败：对方拒绝连接"},
	}
	for _, c := range cases {
		if got := reconnectBannerText(c.reconnecting, c.attempt, c.errText); got != c.want {
			t.Errorf("reconnectBannerText(%v,%d,%q) = %q, want %q",
				c.reconnecting, c.attempt, c.errText, got, c.want)
		}
	}
}

func TestReconnectStateMachine(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})

	if !a.canReconnect(tb) {
		t.Fatal("断线标签应可重连")
	}
	// 手动重连：进入连接中，重复点不重复拨。
	if !a.beginReconnect(tb, 0) || !tb.reconnectingNow() {
		t.Fatal("手动重连应进入连接中")
	}
	if a.beginReconnect(tb, 0) || a.canReconnect(tb) {
		t.Fatal("连接中不应再发起重连")
	}
	// 手动失败：横幅保留原因，不自动续。
	if next := a.finishReconnectFailure(tb, "对方拒绝连接", 0); next != 0 {
		t.Fatalf("手动失败不应排自动重连，next=%d", next)
	}
	if tb.reconnectingNow() || tb.reconnectErrNow() != "对方拒绝连接" || !a.canReconnect(tb) {
		t.Fatal("失败后应可再点重连")
	}
	// 自动重连失败逐次递增，到上限停。
	for attempt := 1; attempt < maxAutoReconnects; attempt++ {
		if !a.beginReconnect(tb, attempt) {
			t.Fatalf("自动第 %d 次应能开始", attempt)
		}
		if next := a.finishReconnectFailure(tb, "超时", attempt); next != attempt+1 {
			t.Fatalf("自动第 %d 次失败后 next=%d, want %d", attempt, next, attempt+1)
		}
		if tb.autoAttemptNow() != attempt+1 {
			t.Fatalf("横幅应显示下一次次数 %d", attempt+1)
		}
	}
	if !a.beginReconnect(tb, maxAutoReconnects) {
		t.Fatal("自动最后一次应能开始")
	}
	if next := a.finishReconnectFailure(tb, "超时", maxAutoReconnects); next != 0 || tb.autoAttemptNow() != 0 {
		t.Fatal("自动到上限应停，横幅回手动重连")
	}
	// 没断线/连接已删不可重连。
	tb.exited.Set(false)
	if a.canReconnect(tb) || a.beginReconnect(tb, 0) {
		t.Fatal("未断线不应重连")
	}
	tb.exited.Set(true)
	tb.connID = "missing"
	if a.canReconnect(tb) {
		t.Fatal("连接不存在不应重连")
	}
}

func TestAutoReconnectTimerInvalidation(t *testing.T) {
	a := fakeApp(t)
	a.settings.AutoReconnect = true
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})

	a.scheduleAutoReconnect(tb, 1)
	gen := tb.autoGen
	if !a.autoReconnectValid(tb, gen) {
		t.Fatal("刚排的自动重连应有效")
	}
	// 手动重连作废计时。
	if !a.beginReconnect(tb, 0) {
		t.Fatal("手动重连应能开始")
	}
	if a.autoReconnectValid(tb, gen) {
		t.Fatal("手动重连后旧计时应作废")
	}
	a.finishReconnectFailure(tb, "失败", 0)
	// 关掉自动重连设置后计时作废。
	a.scheduleAutoReconnect(tb, 1)
	gen = tb.autoGen
	a.settings.AutoReconnect = false
	if a.autoReconnectValid(tb, gen) {
		t.Fatal("关设置后自动重连应作废")
	}
	a.settings.AutoReconnect = true
	// 标签关掉后作废。
	a.tabs.Set(nil)
	if a.autoReconnectValid(tb, gen) {
		t.Fatal("标签已关自动重连应作废")
	}
}

// 假拨号失败走完整 reconnectTabAttempt 的前半段状态：
// 注入错误后 begin 已置连接中，失败文案映射正确。
func TestReconnectDialFailureText(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})
	a.reconnectDial = func(store.Connection) (*sshconn.Session, sshconn.Config, error) {
		return nil, sshconn.Config{}, errors.New("dial tcp: connection refused")
	}
	if _, _, err := a.dialReconnect(store.Connection{ID: "c1"}); err == nil {
		t.Fatal("假拨号应失败")
	} else if got := reconnectErrorText(err, tb.detail); got != "对方拒绝连接，检查主机、端口和 SSH 服务是否在运行。" {
		t.Fatalf("失败文案 = %q", got)
	}
}
