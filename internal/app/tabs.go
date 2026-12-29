// 标签管理与快捷命令发送。
package app

import (
	"github.com/Abcd789JK/liteshell/internal/commands"
)

// canSend 当前标签能不能发命令：有会话、没断开、不在重连中。
// 渲染里调用会订阅状态信号，断线/重连时占位与卡片跟着变。
func canSend(t *tab) bool {
	if t == nil || t.term == nil || t.snapshot().sess == nil {
		return false
	}
	if t.exited != nil && t.exited.Get() {
		return false
	}
	return t.reconnecting == nil || !t.reconnecting.Get()
}

// cmdPlaceholder 命令框占位：断开/重连中明说发不了，输入保留等重连。
func cmdPlaceholder(t *tab) string {
	switch {
	case t != nil && t.reconnecting != nil && t.reconnecting.Get():
		return "正在重连，连接后可发送"
	case !canSend(t):
		return "已断开，重新连接后可发送"
	default:
		return "输入命令，回车发送"
	}
}

// sendHintText 命令页提示：点不动的提示优先，其次按连接状态。
func (a *app) sendHintText() string {
	t := a.active()
	if canSend(t) {
		return ""
	}
	if a.cmdSendHint != nil && a.cmdSendHint.Get() != "" {
		return a.cmdSendHint.Get()
	}
	switch {
	case t == nil:
		return "连接后可用，右键可编辑"
	case t.reconnecting != nil && t.reconnecting.Get():
		return "正在重连，连接后可发送，右键可编辑"
	default:
		return "已断开，重新连接后可发送，右键可编辑"
	}
}

func (a *app) sendQuick(c commands.Command) {
	if !canSend(a.active()) {
		// 不先弹危险确认再吞掉：点不动就在命令页顶部说明。
		if a.cmdSendHint != nil {
			switch t := a.active(); {
			case t == nil:
				a.cmdSendHint.Set("连接后可用，右键可编辑")
			case t.reconnectingNow():
				a.cmdSendHint.Set("正在重连，连接后可发送，右键可编辑")
			default:
				a.cmdSendHint.Set("已断开，重新连接后可发送，右键可编辑")
			}
		}
		return
	}
	if a.cmdSendHint != nil {
		a.cmdSendHint.Set("")
	}
	if commands.NeedsConfirm(c.Name) && a.getSettings().DangerConfirm {
		t := a.active()
		a.pendingCmd, a.pendingTab, a.pendingGen = c.Command, t, t.snapshot().gen
		a.confirmOpen.Set(true)
		return
	}
	a.sendToActive(c.Command)
}

// confirmPendingCmd 危险命令确认只发回打开确认时的标签/代数，
// 确认期间切标签或重连不发错主机。
func (a *app) confirmPendingCmd() {
	t, gen, cmd := a.pendingTab, a.pendingGen, a.pendingCmd
	a.pendingCmd, a.pendingTab = "", nil
	if t == nil || a.active() != t || t.snapshot().gen != gen || !canSend(t) {
		if a.cmdSendHint != nil {
			a.cmdSendHint.Set("标签或连接已变化，命令未发送")
		}
		return
	}
	t.term.Send([]byte(cmd + "\r"))
}

// sendToActive 等价在当前终端键入命令加回车，断开时不静默吞。
func (a *app) sendToActive(cmd string) bool {
	t := a.active()
	if !canSend(t) {
		return false
	}
	t.term.Send([]byte(cmd + "\r"))
	return true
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
	if a.activeTab.Peek() != id {
		// 过滤词/树右键选中是界面全局态，切标签不清会串到新标签。
		if a.fileFilter != nil {
			a.fileFilter.Set("")
		}
		a.treeSel = ""
	}
	a.activeTab.Set(id)
	a.retargetFind(id)
	a.showFiles()
	a.showMonCache()
	a.wakeMonitor()
}

// disconnectedMonView 断开时显示什么：有旧数据保留但明确标注是
// 断开前的，不让旧 CPU/内存/服务冒充实时；没数据只报已断开。
func disconnectedMonView(host string, cache *monView) *monView {
	if cache != nil && cache.hasData {
		v := *cache
		v.status = "已断开，显示断开前数据"
		v.stale = false
		return &v
	}
	return &monView{host: host, status: "已断开"}
}

// showMonCache 把当前标签缓存的监控快照立刻上屏；没缓存显示对应占位。
// 断开判断在缓存之前：切回断开的标签不先闪无标注旧数据。
func (a *app) showMonCache() {
	t := a.active()
	switch {
	case t == nil:
		a.monData.Set(&monView{})
		a.monIfaces.Set(nil)
	case t.exited.Peek():
		v := disconnectedMonView(t.host, t.monCache)
		if v.hasData {
			v = applyIfaceToView(v, a.getSettings().MonitorIface)
			a.monIfaces.Set(t.monIfaces)
			a.monIfaceSel.Set(a.getSettings().MonitorIface)
		} else {
			a.monIfaces.Set(nil) // 无缓存别留上个标签的网卡列表
		}
		a.monData.Set(v)
	case t.monCache != nil:
		a.monData.Set(applyIfaceToView(t.monCache, a.getSettings().MonitorIface))
		a.monIfaces.Set(t.monIfaces)
		a.monIfaceSel.Set(a.getSettings().MonitorIface)
	default:
		a.monData.Set(&monView{host: t.host, status: "采集中…"})
		a.monIfaces.Set(nil)
	}
}

// wakeMonitor 通知监控循环立刻采一轮（合并多次唤醒，不阻塞）。
func (a *app) wakeMonitor() { a.wakeMonitorMode(true) }

// wakeMonitorLight 切网卡用：只补速率点，不带 df、不查 shell 目录。
func (a *app) wakeMonitorLight() { a.wakeMonitorMode(false) }

func (a *app) wakeMonitorMode(full bool) {
	if full {
		a.monFull.Store(true) // 全采永不被已排队的轻采覆盖
	}
	if a.monWake == nil {
		return
	}
	select {
	case a.monWake <- struct{}{}:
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

// containsTab 标签是否还在列表里（closeTab 存活守卫用，不看 closed）。
func containsTab(tabs []*tab, t *tab) bool {
	for _, x := range tabs {
		if x == t {
			return true
		}
	}
	return false
}

func (a *app) closeTab(t *tab) {
	if t == nil || !containsTab(a.tabs.Peek(), t) {
		return // 已关/不在列表：重复关不重复取消传输与关会话
	}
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
