// 标签管理与快捷命令发送。
package app

import (
	"github.com/Abcd789JK/liteshell/internal/commands"
)

func (a *app) sendQuick(c commands.Command) {
	if commands.NeedsConfirm(c.Name) && a.getSettings().DangerConfirm {
		a.pendingCmd = c.Command
		a.confirmOpen.Set(true)
		return
	}
	a.sendToActive(c.Command)
}

// sendToActive 等价在当前终端键入命令加回车。
func (a *app) sendToActive(cmd string) {
	t := a.active()
	if t == nil || t.term == nil {
		return
	}
	t.term.Send([]byte(cmd + "\r"))
}

func (a *app) active() *tab { return a.tabByID(a.activeTab.Get()) }

func (a *app) tabByID(id string) *tab {
	for _, t := range a.tabs.Peek() {
		if t.id == id {
			return t
		}
	}
	return nil
}

// appendTab/removeTab 拷贝新切片再换：监控 goroutine 并发读旧切片时
// 不写共享 backing（原地 append/过滤会与后台遍历竞态）。
func appendTab(tabs []*tab, t *tab) []*tab {
	out := make([]*tab, len(tabs)+1)
	copy(out, tabs)
	out[len(tabs)] = t
	return out
}

func removeTab(tabs []*tab, t *tab) []*tab {
	out := make([]*tab, 0, len(tabs))
	for _, x := range tabs {
		if x != t {
			out = append(out, x)
		}
	}
	return out
}

// addTab 可能从拨号 goroutine 调用，界面状态一律回主线程改。
// 关窗后拨号才完成：不装回，直接关掉新会话。
func (a *app) addTab(t *tab) {
	runOnMain(func() {
		if a.closed.Load() {
			old := t.invalidateSnap(true)
			t.closeFiles()
			if t.term != nil {
				t.term.Close()
			}
			if old.sess != nil {
				old.sess.Close()
			}
			return
		}
		a.tabs.Set(appendTab(a.tabs.Peek(), t))
		// 自动选中关掉时新标签后台连接，留在当前标签；没标签时必须选中。
		if a.getSettings().AutoSelectTab || a.activeTab.Peek() == "" {
			a.setActive(t.id)
		}
	})
}

// markExitedGen 终端的 OnExit 在它自己的 goroutine 里跑，同样回主线程。
// gen 对不上是重连前旧终端的退出，不误报断线。
// 自然断线与手动断开对齐：作废快照、关 SFTP 与旧会话（含转发），
// 不留半死会话给编辑器/目录树继续用。自动重连随后走 beginReconnect，
// 旧会话已关不影响拨号（begin 拿到的 old.sess 为空）。
func (a *app) markExitedGen(t *tab, gen int64) {
	runOnMain(func() {
		if t.snapshot().gen != gen || t.reconnectingNow() {
			return
		}
		t.exited.Set(true)
		a.cancelTabTransfers(t) // 自然断线同手动断开：传输按已取消收尾
		old := t.invalidateSnap(false)
		t.closeFiles()
		if old.sess != nil {
			go old.sess.Close() // 关连接可能触发终端退出回调，代数已变会被挡下
		}
		if a.activeTab.Peek() == t.id {
			a.showFiles()
			a.showMonCache()
		}
		if !t.manualDiscNow() {
			a.maybeReconnect(t)
		}
	})
}

// setActive 切标签并让 SFTP 面板跟随，主线程调用。
// 监控先显示该标签缓存的快照（历史图也在里面），再唤醒立即采集一轮，
// 不等下一个轮询周期；跟随 cd 的目录查询也在同一轮里做。
func (a *app) setActive(id string) {
	a.activeTab.Set(id)
	a.retargetFind(id)
	a.showFiles()
	a.showMonCache()
	a.wakeMonitor()
}

// showMonCache 把当前标签缓存的监控快照立刻上屏；没缓存显示对应占位。
func (a *app) showMonCache() {
	t := a.active()
	switch {
	case t == nil:
		a.monData.Set(&monView{})
		a.monIfaces.Set(nil)
	case t.monCache != nil:
		a.monData.Set(applyIfaceToView(t.monCache, a.getSettings().MonitorIface))
		a.monIfaces.Set(t.monIfaces)
		a.monIfaceSel.Set(a.getSettings().MonitorIface)
	case t.exited.Peek():
		a.monData.Set(&monView{host: t.host, status: "已断开"})
	default:
		a.monData.Set(&monView{host: t.host, status: "采集中…"})
	}
}

// wakeMonitor 通知监控循环立刻采一轮（合并多次唤醒，不阻塞）。
func (a *app) wakeMonitor() { a.wakeMonitorMode(true) }

// wakeMonitorLight 切网卡用：只补速率点，不带 df、不查 shell 目录。
func (a *app) wakeMonitorLight() { a.wakeMonitorMode(false) }

func (a *app) wakeMonitorMode(full bool) {
	if a.monWake == nil {
		return
	}
	select {
	case a.monWake <- full:
	default:
	}
}

// closeTabUI 点 × 关标签，设置里开了关闭确认就先问。
func (a *app) closeTabUI(t *tab) {
	if a.getSettings().ConfirmCloseSession {
		a.closeTabTarget = t
		a.closeTabOpen.Set(true)
		return
	}
	a.closeTab(t)
}

func (a *app) closeTab(t *tab) {
	t.autoGen++
	a.cancelTabTransfers(t)
	old := t.invalidateSnap(true)
	t.closeFiles()
	if t.term != nil {
		t.term.Close()
	}
	if old.sess != nil {
		old.sess.Close()
	}
	out := removeTab(a.tabs.Peek(), t)
	a.tabs.Set(out)
	if a.activeTab.Peek() == t.id {
		next := ""
		if len(out) > 0 {
			next = out[len(out)-1].id
		}
		a.setActive(next)
	}
}

// connect 用户发起的连接（双击/右键菜单）：勾了「连接后关闭窗口」
// 就先关连接管理再拨号。等连接成功才关的话，首次连接的主机密钥
// 确认弹窗在主窗口层，会被独立窗口的连接管理挡住。失败或取消
// 信任不自动重开，快速连接页和工具栏都能再开。
// 自动重连不走这里，不会关用户正看着的管理器。
