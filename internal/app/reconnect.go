// 连接/断开切换与手动/自动重连：都在原标签换新会话，不新开标签。
package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/Abcd789JK/liteshell/internal/knownhosts"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// autoReconnectDelay 断线后等多久自动重连，失败后下一轮也等这么久。
var autoReconnectDelay = 3 * time.Second

const maxAutoReconnects = 5

// 重连状态信号懒创建：截图/单测里手工拼的标签没这些信号也不能崩。
func (t *tab) ensureReconnectSignals() {
	if t.reconnecting == nil {
		t.reconnecting = ui.NewSignal(false)
	}
	if t.autoAttempt == nil {
		t.autoAttempt = ui.NewSignal(0)
	}
	if t.reconnectErr == nil {
		t.reconnectErr = ui.NewSignal("")
	}
	if t.manualDisc == nil {
		t.manualDisc = ui.NewSignal(false)
	}
}

func (t *tab) reconnectingNow() bool {
	return t.reconnecting != nil && t.reconnecting.Peek()
}

func (t *tab) autoAttemptNow() int {
	if t.autoAttempt == nil {
		return 0
	}
	return t.autoAttempt.Peek()
}

func (t *tab) manualDiscNow() bool {
	return t.manualDisc != nil && t.manualDisc.Peek()
}

func (t *tab) reconnectErrNow() string {
	if t.reconnectErr == nil {
		return ""
	}
	return t.reconnectErr.Peek()
}

// reconnectStatusText 标签/按钮提示文案：自动重连报第几次，失败带原因。
func reconnectStatusText(reconnecting bool, autoAttempt int, errText string, manual bool) string {
	switch {
	case autoAttempt > 0:
		return fmt.Sprintf("连接已断开，正在自动重连（第 %d 次）", autoAttempt)
	case reconnecting:
		return "正在重新连接…"
	case errText != "":
		return "连接已断开，重连失败：" + errText
	case manual:
		return "已断开连接"
	default:
		return "连接已断开"
	}
}

// canReconnect 标签右键菜单与切换按钮共用的可用判断。
func (a *app) canReconnect(t *tab) bool {
	if t == nil || t.connID == "" || t.exited == nil || !t.exited.Peek() || t.reconnectingNow() {
		return false
	}
	conn := a.cfg.Find(t.connID)
	return conn != nil && !conn.Deleted
}

// beginReconnect 进入重连中状态，attempt 为 0 是手动、>0 是自动第几次。
// 同时作废还没到点的自动重连计时，手动点了不重复拨。
// beginReconnect 返回作废前的快照与本次重连占用的新代数。
func (a *app) beginReconnect(t *tab, attempt int) (sessSnap, int64, bool) {
	if t == nil || t.connID == "" || t.exited == nil || !t.exited.Peek() || t.reconnectingNow() {
		return sessSnap{}, 0, false
	}
	a.cancelTabTransfers(t)        // 旧会话传输按已取消收尾
	old := t.invalidateSnap(false) // 先作废旧代数，旧任务回写全被挡下
	t.closeFiles()                 // 旧 SFTP 立刻关，断开态不再走旧会话
	t.autoGen++
	t.ensureReconnectSignals()
	t.manualDisc.Set(false)
	t.reconnecting.Set(true)
	t.autoAttempt.Set(attempt)
	t.reconnectErr.Set("")
	if a.activeTab != nil && a.active() == t && a.fileReady != nil {
		a.showFiles() // 空状态切到「正在重新连接…」
	}
	return old, old.gen + 1, true
}

// finishReconnectFailure 重连失败：记原因，可再点切换按钮重试。
// 自动重连没到上限返回下一次次数，调用方排计时；手动失败不自动续。
func (a *app) finishReconnectFailure(t *tab, errText string, attempt int) int {
	t.ensureReconnectSignals()
	t.reconnecting.Set(false)
	t.reconnectErr.Set(errText)
	if a.activeTab != nil && a.active() == t && a.fileReady != nil {
		a.showFiles() // 空状态回到「已断开」+ 重新连接按钮
	}
	if attempt > 0 && attempt < maxAutoReconnects {
		t.autoAttempt.Set(attempt + 1)
		return attempt + 1
	}
	t.autoAttempt.Set(0)
	return 0
}

// disposeOldReconnect 本次重连 attempt 拥有旧会话：失败/早退/标签已关时
// 关掉旧 sess（含转发）与残留 SFTP，不留无人关闭的旧连接。
// 成功路径由 finishReconnectSuccess 关，不走这里（会误关新客户端）。
func (a *app) disposeOldReconnect(t *tab, old sessSnap) {
	t.closeFiles()
	if old.sess != nil {
		old.sess.Close()
	}
}

// reconnectTab 手动重连入口（切换按钮/标签右键菜单），主线程调用。
func (a *app) reconnectTab(t *tab) { a.reconnectTabAttempt(t, 0) }

func (a *app) reconnectTabAttempt(t *tab, attempt int) {
	old, gen, ok := a.beginReconnect(t, attempt)
	if !ok {
		return
	}
	conn := a.cfg.Find(t.connID)
	if conn == nil || conn.Deleted {
		a.disposeOldReconnect(t, old)
		a.finishReconnectFailure(t, "连接找不到了，编辑连接检查后重试。", 0)
		errorDialog("重新连接失败", "连接找不到了，编辑连接检查后重试。")
		return
	}
	if err := a.cfg.ValidateJump(conn.ID, conn.JumpID); err != nil {
		a.disposeOldReconnect(t, old)
		a.finishReconnectFailure(t, err.Error()+"。", 0)
		errorDialog("重新连接失败", err.Error()+"。")
		return
	}
	c := *conn
	snap := a.cfg.Clone() // 主线程取快照，后台拨号不再读 a.cfg
	if old.sess != nil {
		old.sess.CloseForwards() // 先释放本地/动态转发端口，不然新会话起不来
	}
	go func() {
		defer recoverPanic("重连")
		sess, dial, err := a.dialReconnect(snap, c)
		runOnMain(func() {
			if !a.tabAlive(t) { // 关标签/关窗后完成：新旧会话都关，不装回
				if sess != nil {
					sess.Close()
				}
				a.disposeOldReconnect(t, old)
				return
			}
			if err != nil {
				a.disposeOldReconnect(t, old) // 拨号失败旧会话也关，重试不再引用丢失
				errText := reconnectErrorText(err, t.detail)
				next := a.finishReconnectFailure(t, errText, attempt)
				if next > 0 {
					a.scheduleAutoReconnect(t, next)
				} else {
					// 手动失败或自动到上限才弹窗，自动重试中不打断。
					errorDialog("重新连接失败", errText)
				}
				return
			}
			a.finishReconnectSuccess(t, sess, dial, c, attempt, old, gen)
		})
	}()
}

func (a *app) tabAlive(t *tab) bool {
	if a.closed.Load() {
		return false // 关窗后一切完成回写/装回都挡下
	}
	for _, x := range a.tabs.Peek() {
		if x == t {
			return true
		}
	}
	return false
}

// dialReconnect 组装参数（含跳板/转发）并拨号，后台 goroutine 调用。
func (a *app) dialReconnect(snap *store.Config, c store.Connection) (*sshconn.Session, sshconn.Config, error) {
	if a.reconnectDial != nil { // 单测注入假拨号
		return a.reconnectDial(c)
	}
	dial, err := a.resolveDialFrom(snap, c, false)
	if err != nil {
		return nil, dial, err
	}
	sess, err := a.dialSession(dial)
	return sess, dial, err
}

// dialSession 拨号共用段：主机密钥确认、超时、保活按当前设置。
func (a *app) dialSession(dial sshconn.Config) (*sshconn.Session, error) {
	dial.VerifyHostKey = a.verifyHostKey
	if dial.Jump != nil {
		dial.Jump.VerifyHostKey = a.verifyHostKey
	}
	cur := a.getSettings()
	dial.Timeout = time.Duration(cur.ConnectTimeoutSec) * time.Second
	dial.Keepalive = time.Duration(cur.KeepaliveSec) * time.Second
	return sshconn.Dial(dial)
}

// reconnectErrorText 重连失败弹窗的人话。
func reconnectErrorText(err error, detail string) string {
	if errors.Is(err, knownhosts.ErrRejected) {
		return "已取消信任主机密钥。"
	}
	if errors.Is(err, knownhosts.ErrMismatch) {
		return "主机密钥变了，未更新指纹，已取消连接。"
	}
	var de *dialError
	if errors.As(err, &de) {
		return de.body
	}
	_, human := connectError(err, detail)
	return human
}

// finishReconnectSuccess 新会话换进原标签：终端重建，文件/监控状态清掉重采。
func (a *app) finishReconnectSuccess(t *tab, sess *sshconn.Session, dial sshconn.Config, c store.Connection, attempt int, old sessSnap, gen int64) {
	opts := a.termOptions()
	opts.ShellIntegration = true
	opts.Conn = newTermConn(sess)
	opts.NoExitMessage = true // 断开文案由 termConn 中文注入
	opts.OnExit = func(int) { a.markExitedGen(t, gen) }
	opts.OnDirChange = func(dir string) {
		a.onTermDir(t, sessSnap{sess: sess, gen: gen}, dir)
	}
	a.wireTermKeys(t, &opts)
	term, err := terminal.New(opts)
	if err != nil {
		sess.Close()
		a.disposeOldReconnect(t, old)
		next := a.finishReconnectFailure(t, "终端起不来，详情在配置目录的 crash.log 里。", attempt)
		if next > 0 {
			a.scheduleAutoReconnect(t, next)
		}
		return
	}
	t.closeFiles()
	if t.term != nil {
		t.term.Close() // 旧终端退出回调带旧 gen，不会误报断线
	}
	if old.sess != nil {
		old.sess.Close()
	}
	t.storeSnap(sessSnap{sess: sess, gen: gen})
	t.term = term
	t.title = c.Name
	t.detail = fmt.Sprintf("%s@%s:%d", c.User, c.Host, c.Port)
	t.host = dial.Host
	t.forwards = sess.ForwardStatus()
	t.reconnects = 0 // 连上了，下次断线从第 1 次重新数
	t.monCache = nil
	t.monIfaces = nil
	t.fileDir, t.fileHome, t.fileSel = "", "", ""
	t.fileEntries = nil
	t.fileErr, t.fileErrDetail = "", ""
	t.fileLoading = false
	t.tree = nil
	t.termDir, t.shellDir, t.shellPID = "", "", 0
	t.ensureReconnectSignals()
	t.reconnecting.Set(false)
	t.autoAttempt.Set(0)
	t.reconnectErr.Set("")
	t.manualDisc.Set(false)
	t.exited.Set(false)
	if a.termVer != nil {
		a.termVer.Set(a.termVer.Peek() + 1) // 终端视图换新终端重建
	}
	if a.activeTab.Peek() == t.id {
		a.setActive(t.id)
	} else {
		a.wakeMonitor()
	}
	for _, st := range sess.ForwardStatus() {
		if !st.Active && !st.Rule.Disabled {
			errorDialogRaw("端口转发没起来", st.Rule.Describe()+" 没启动，SSH 连接不受影响。", st.Err)
		}
		if st.Active && !sshconn.IsLoopbackListen(st.Rule.ListenAddr) {
			errorDialog("转发监听在非本机地址", st.Rule.Describe()+" 局域网里其他设备能连进来（动态 SOCKS 无认证）。不需要就编辑连接改回 127.0.0.1。")
		}
	}
}

// scheduleAutoReconnect 排一轮自动重连；计时期间手动重连/关标签/关设置都作废。
func (a *app) scheduleAutoReconnect(t *tab, attempt int) {
	if attempt <= 0 || attempt > maxAutoReconnects || t.manualDiscNow() {
		return
	}
	t.ensureReconnectSignals()
	t.autoAttempt.Set(attempt)
	t.autoGen++
	gen := t.autoGen
	onMain := runOnMain // 先捕获，后台 goroutine 不读全局
	go func() {
		time.Sleep(autoReconnectDelay)
		onMain(func() {
			if !a.autoReconnectValid(t, gen) {
				if a.tabAlive(t) && t.autoGen == gen {
					t.autoAttempt.Set(0)
				}
				return
			}
			a.reconnectTabAttempt(t, attempt)
		})
	}()
}

func (a *app) autoReconnectValid(t *tab, gen int) bool {
	return a.tabAlive(t) && t.autoGen == gen && t.exited.Peek() && !t.manualDiscNow() &&
		!t.reconnectingNow() && a.getSettings().AutoReconnect
}

// maybeReconnect 断线自动重连入口：开启才排第 1 次（已试次数接着数）。
func (a *app) maybeReconnect(t *tab) {
	cur := a.getSettings()
	// 自然断线已作废快照并关旧会话，sess 为空是常态，不再拿它当判据。
	if a.closed.Load() || !cur.AutoReconnect || t.manualDiscNow() || t.connID == "" || t.reconnects >= maxAutoReconnects {
		return
	}
	conn := a.cfg.Find(t.connID)
	if conn == nil || conn.Deleted {
		return
	}
	a.scheduleAutoReconnect(t, t.reconnects+1)
}

// disconnectTab 主动断开当前会话：终端保留，不触发自动重连。
func (a *app) disconnectTab(t *tab) bool {
	if t == nil || t.connID == "" || t.exited == nil || t.exited.Peek() || t.reconnectingNow() {
		return false
	}
	t.ensureReconnectSignals()
	t.autoGen++ // 作废可能排着的自动重连计时
	t.manualDisc.Set(true)
	t.autoAttempt.Set(0)
	t.reconnectErr.Set("")
	t.reconnects = 0
	t.exited.Set(true)
	a.cancelTabTransfers(t)
	old := t.invalidateSnap(false)
	t.closeFiles()
	if old.sess != nil {
		go old.sess.Close() // 关连接触发终端退出回调，manualDisc 挡住自动重连
	}
	if a.activeTab.Peek() == t.id {
		a.showFiles()
		a.showMonCache()
	}
	return true
}

// toggleConn 切换按钮：已连接点断开，已断开点重连，连接中不理。
func (a *app) toggleConn(t *tab) {
	if t == nil || t.reconnectingNow() {
		return
	}
	if t.exited != nil && t.exited.Peek() {
		a.reconnectTab(t)
		return
	}
	a.disconnectTab(t)
}

// connToggleState 切换按钮三态，纯判断供单测。
func connToggleState(t *tab) (label string, enabled bool) {
	switch {
	case t == nil || t.connID == "":
		return "断开连接", false
	case t.reconnectingNow():
		return "连接中…", false
	case t.exited != nil && t.exited.Peek():
		return "重新连接", true
	default:
		return "断开连接", true
	}
}

// connToggleText 切换按钮的可见文字，动作写明不靠图标颜色猜。
func connToggleText(t *tab) string {
	switch {
	case t != nil && t.reconnectingNow():
		return "连接中…"
	case t != nil && t.exited != nil && t.exited.Peek():
		return "重新连接"
	default:
		return "断开"
	}
}

// connToggleBtn 命令框外历史按钮后的连接/断开描边按钮，作用于当前标签；无标签不显示。
// 文字写明动作，图标颜色只作辅助；连接中转圈禁用。
func (a *app) connToggleBtn(pal cmdPalette) {
	ui.Dynamic(func() {
		t := a.tabByID(a.activeTab.Get())
		if t == nil {
			return
		}
		// 订阅状态信号，断线/重连时图标跟着变。
		exited := t.exited.Get()
		reconnecting := t.reconnecting != nil && t.reconnecting.Get()
		auto := 0
		if t.autoAttempt != nil {
			auto = t.autoAttempt.Get()
		}
		manual := t.manualDisc != nil && t.manualDisc.Get()
		errText := ""
		if t.reconnectErr != nil {
			errText = t.reconnectErr.Get()
		}
		label, enabled := connToggleState(t)
		tip := label
		if exited && !reconnecting {
			tip = reconnectStatusText(false, auto, errText, manual) + "，点此重新连接"
		}
		iconColor := pal.green
		if reconnecting {
			iconColor = pal.blue
		} else if exited {
			iconColor = pal.red
		}
		row := ui.Row().Style(btn, s.Height(28), s.Radius(14), s.FontSize(textCaption), s.Padding(0, space5),
			s.Background(pal.pill), s.BorderColor(pal.border), s.TextColor(pal.fg),
			s.Hover(s.Background(pal.hover), s.BorderColor(pal.border)),
			s.Pressed(s.Background(pal.hover)),
			s.Disabled(s.Background(pal.pill), s.BorderColor(pal.border), s.TextColor(pal.muted)),
			s.Gap(space2), s.Align(s.Center)).Focusable().Role(ui.RoleButton).
			Label(label).Tooltip(tip).
			Disabled(func() bool { return !enabled }).
			OnClick(func() { a.toggleConn(t) })
		row.Children(func() {
			if reconnecting {
				spinner("连接中")
			} else {
				icon := iconPlug
				if exited {
					icon = iconUnplug
				}
				ui.Icon(iconSized(icon, 15)).Style(s.FontSize(textTitle), s.TextColor(iconColor))
			}
			ui.Text(connToggleText(t)).Style(s.FontSize(textCaption), s.MaxLines(1), s.NoShrink(true))
		})
	})
}

// tabMenu 标签右键菜单：重新连接（断线才可用）/关闭标签。
func (a *app) tabMenu(m *ui.Menu, t *tab) {
	menuStyle(m)
	menuAdd(m, "重新连接", a.canReconnect(t), func() { a.reconnectTab(t) })
	_, canDisc := connToggleState(t)
	menuAdd(m, "断开连接", canDisc && t.exited != nil && !t.exited.Peek(), func() { a.disconnectTab(t) })
	m.Separator()
	menuAdd(m, "关闭标签", true, func() { a.closeTabUI(t) })
}
