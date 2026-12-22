package app

import (
	"errors"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo/ui"
)

// fakeExitedTab 造一个已断开的假标签（假会话只占位，不真拨号）。
func fakeExitedTab() *tab {
	tb := &tab{id: "t1", connID: "c1", title: "server-1",
		exited: ui.NewSignal(true)}
	tb.storeSnap(sessSnap{sess: &sshconn.Session{}, gen: 1})
	return tb
}

func TestReconnectStatusText(t *testing.T) {
	cases := []struct {
		reconnecting bool
		attempt      int
		errText      string
		manual       bool
		want         string
	}{
		{false, 0, "", false, "连接已断开"},
		{false, 0, "", true, "已断开连接"},
		{true, 0, "", false, "正在重新连接…"},
		{false, 2, "", false, "连接已断开，正在自动重连（第 2 次）"},
		{true, 3, "", false, "连接已断开，正在自动重连（第 3 次）"},
		{false, 0, "对方拒绝连接", false, "连接已断开，重连失败：对方拒绝连接"},
	}
	for _, c := range cases {
		if got := reconnectStatusText(c.reconnecting, c.attempt, c.errText, c.manual); got != c.want {
			t.Errorf("reconnectStatusText(%v,%d,%q,%v) = %q, want %q",
				c.reconnecting, c.attempt, c.errText, c.manual, got, c.want)
		}
	}
}

func TestConnToggleDisconnect(t *testing.T) {
	a := fakeApp(t)
	a.settings.AutoReconnect = true
	tb := fakeExitedTab()
	tb.exited.Set(false)
	a.tabs.Set([]*tab{tb})
	a.activeTab.Set(tb.id)
	if label, enabled := connToggleState(tb); label != "断开连接" || !enabled {
		t.Fatalf("已连接按钮 = %q/%v", label, enabled)
	}
	// 主动断开：进已断开态、标 manual、不排自动重连。
	if !a.disconnectTab(tb) || !tb.exited.Peek() || !tb.manualDiscNow() {
		t.Fatal("主动断开应进已断开态并标 manual")
	}
	if label, enabled := connToggleState(tb); label != "重新连接" || !enabled {
		t.Fatalf("已断开按钮 = %q/%v", label, enabled)
	}
	a.scheduleAutoReconnect(tb, 1)
	if a.autoReconnectValid(tb, tb.autoGen) {
		t.Fatal("主动断开后自动重连应作废")
	}
	a.maybeReconnect(tb)
	if tb.autoAttemptNow() != 0 {
		t.Fatal("主动断开不应排自动重连")
	}
	// 再点重连：begin 清 manual，进连接中，按钮禁用。
	if _, _, ok := a.beginReconnect(tb, 0); !ok || tb.manualDiscNow() {
		t.Fatal("重连开始应清 manual")
	}
	if label, enabled := connToggleState(tb); label != "连接中…" || enabled {
		t.Fatalf("连接中按钮 = %q/%v", label, enabled)
	}
	a.finishReconnectFailure(tb, "对方拒绝连接", 0)
	// 无连接 ID（快速连接）按钮禁用，断开也不生效。
	tb.connID = ""
	tb.exited.Set(false)
	if _, enabled := connToggleState(tb); enabled || a.disconnectTab(tb) {
		t.Fatal("快速连接标签切换按钮应禁用")
	}
	if label, enabled := connToggleState(nil); enabled || label == "" {
		t.Fatal("无标签按钮应禁用")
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
	if _, _, ok := a.beginReconnect(tb, 0); !ok || !tb.reconnectingNow() {
		t.Fatal("手动重连应进入连接中")
	}
	if _, _, ok := a.beginReconnect(tb, 0); ok || a.canReconnect(tb) {
		t.Fatal("连接中不应再发起重连")
	}
	// 手动失败：记原因，不自动续。
	if next := a.finishReconnectFailure(tb, "对方拒绝连接", 0); next != 0 {
		t.Fatalf("手动失败不应排自动重连，next=%d", next)
	}
	if tb.reconnectingNow() || tb.reconnectErrNow() != "对方拒绝连接" || !a.canReconnect(tb) {
		t.Fatal("失败后应可再点重连")
	}
	// 自动重连失败逐次递增，到上限停。
	for attempt := 1; attempt < maxAutoReconnects; attempt++ {
		if _, _, ok := a.beginReconnect(tb, attempt); !ok {
			t.Fatalf("自动第 %d 次应能开始", attempt)
		}
		if next := a.finishReconnectFailure(tb, "超时", attempt); next != attempt+1 {
			t.Fatalf("自动第 %d 次失败后 next=%d, want %d", attempt, next, attempt+1)
		}
		if tb.autoAttemptNow() != attempt+1 {
			t.Fatalf("状态应记下一次次数 %d", attempt+1)
		}
	}
	if _, _, ok := a.beginReconnect(tb, maxAutoReconnects); !ok {
		t.Fatal("自动最后一次应能开始")
	}
	if next := a.finishReconnectFailure(tb, "超时", maxAutoReconnects); next != 0 || tb.autoAttemptNow() != 0 {
		t.Fatal("自动到上限应停，回手动重连")
	}
	// 没断线/连接已删不可重连。
	tb.exited.Set(false)
	if _, _, ok := a.beginReconnect(tb, 0); a.canReconnect(tb) || ok {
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
	if _, _, ok := a.beginReconnect(tb, 0); !ok {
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
	if _, _, err := a.dialReconnect(a.cfg.Clone(), store.Connection{ID: "c1"}); err == nil {
		t.Fatal("假拨号应失败")
	} else if got := reconnectErrorText(err, tb.detail); got != "对方拒绝连接，检查主机、端口和 SSH 服务是否在运行。" {
		t.Fatalf("失败文案 = %q", got)
	}
}

// 切换按钮可见文字：动作写在脸上，不靠图标颜色猜。
func TestConnToggleText(t *testing.T) {
	tb := fakeExitedTab()
	if got := connToggleText(tb); got != "重新连接" {
		t.Errorf("已断开按钮文字 = %q", got)
	}
	tb.exited.Set(false)
	if got := connToggleText(tb); got != "断开" {
		t.Errorf("已连接按钮文字 = %q", got)
	}
	tb.ensureReconnectSignals()
	tb.reconnecting.Set(true)
	if got := connToggleText(tb); got != "连接中…" {
		t.Errorf("连接中按钮文字 = %q", got)
	}
}

// 会话快照唯一来源：作废递增代数且清空 sess，旧快照回写被挡、
// 当前快照回写放行，关标签后一律挡下。
func TestSessSnapInvalidateAndWriteback(t *testing.T) {
	a := fakeApp(t)
	tb := fakeExitedTab()
	a.tabs.Set([]*tab{tb})
	old := tb.snapshot()
	if old.gen != 1 || old.sess == nil {
		t.Fatalf("初始快照 = %+v", old)
	}
	if !a.currentForWriteback(tb, old) {
		t.Fatal("当前代数回写应放行")
	}
	prev := tb.invalidateSnap(false)
	if prev.gen != 1 || prev.sess == nil {
		t.Fatalf("作废应返回旧快照，got %+v", prev)
	}
	cur := tb.snapshot()
	if cur.gen != 2 || cur.sess != nil || cur.closed {
		t.Fatalf("作废后快照 = %+v", cur)
	}
	if a.currentForWriteback(tb, old) {
		t.Fatal("旧代数回写应被挡下")
	}
	tb.invalidateSnap(true)
	if a.currentForWriteback(tb, tb.snapshot()) {
		t.Fatal("关标签后回写应被挡下")
	}
}

// onMainIfCurrent 真执行路径：当前代数放行，换代数/关标签后旧回写不执行。
func TestOnMainIfCurrentExecutesOnlyCurrent(t *testing.T) {
	a, tb := transferTestApp(t)
	a.tabs = ui.NewSignalFunc[[]*tab]([]*tab{tb}, nil)
	snap := tb.snapshot()
	ran := 0
	a.onMainIfCurrent(tb, snap, func() { ran++ })
	if ran != 1 {
		t.Fatal("当前代数回写应执行")
	}
	tb.invalidateSnap(false)
	a.onMainIfCurrent(tb, snap, func() { ran++ })
	if ran != 1 {
		t.Fatal("旧代数回写不应执行")
	}
	cur := tb.snapshot()
	tb.invalidateSnap(true)
	a.onMainIfCurrent(tb, cur, func() { ran++ })
	if ran != 1 {
		t.Fatal("关标签后回写不应执行")
	}
}
