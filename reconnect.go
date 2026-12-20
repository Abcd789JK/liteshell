// 断线横幅与手动/自动重连：都在原标签换新会话，不新开标签。
package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/Abcd789JK/liteshell/internal/knownhosts"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo"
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

func (t *tab) reconnectErrNow() string {
	if t.reconnectErr == nil {
		return ""
	}
	return t.reconnectErr.Peek()
}

// reconnectBannerText 横幅文案：自动重连报第几次，失败带原因。
func reconnectBannerText(reconnecting bool, autoAttempt int, errText string) string {
	switch {
	case autoAttempt > 0:
		return fmt.Sprintf("连接已断开，正在自动重连（第 %d 次）", autoAttempt)
	case reconnecting:
		return "连接已断开，正在重新连接…"
	case errText != "":
		return "连接已断开，重连失败：" + errText
	default:
		return "连接已断开"
	}
}

// canReconnect 标签右键菜单与横幅按钮共用的可用判断。
func (a *app) canReconnect(t *tab) bool {
	if t == nil || t.connID == "" || t.exited == nil || !t.exited.Peek() || t.reconnectingNow() {
		return false
	}
	conn := a.cfg.Find(t.connID)
	return conn != nil && !conn.Deleted
}

// beginReconnect 进入重连中状态，attempt 为 0 是手动、>0 是自动第几次。
// 同时作废还没到点的自动重连计时，手动点了不重复拨。
func (a *app) beginReconnect(t *tab, attempt int) bool {
	if t == nil || t.connID == "" || t.exited == nil || !t.exited.Peek() || t.reconnectingNow() {
		return false
	}
	t.autoGen++
	t.ensureReconnectSignals()
	t.reconnecting.Set(true)
	t.autoAttempt.Set(attempt)
	t.reconnectErr.Set("")
	return true
}

// finishReconnectFailure 重连失败：横幅保留可再点。
// 自动重连没到上限返回下一次次数，调用方排计时；手动失败不自动续。
func (a *app) finishReconnectFailure(t *tab, errText string, attempt int) int {
	t.ensureReconnectSignals()
	t.reconnecting.Set(false)
	t.reconnectErr.Set(errText)
	if attempt > 0 && attempt < maxAutoReconnects {
		t.autoAttempt.Set(attempt + 1)
		return attempt + 1
	}
	t.autoAttempt.Set(0)
	return 0
}

// reconnectTab 手动重连入口（横幅按钮/标签右键菜单），主线程调用。
func (a *app) reconnectTab(t *tab) { a.reconnectTabAttempt(t, 0) }

func (a *app) reconnectTabAttempt(t *tab, attempt int) {
	if !a.beginReconnect(t, attempt) {
		return
	}
	conn := a.cfg.Find(t.connID)
	if conn == nil || conn.Deleted {
		a.finishReconnectFailure(t, "连接找不到了，编辑连接检查后重试。", 0)
		return
	}
	if err := a.cfg.ValidateJump(conn.ID, conn.JumpID); err != nil {
		a.finishReconnectFailure(t, err.Error()+"。", 0)
		return
	}
	c := *conn
	go func() {
		defer recoverPanic("重连")
		sess, dial, err := a.dialReconnect(c)
		mygo.RunOnMain(func() {
			if !a.tabAlive(t) {
				if sess != nil {
					sess.Close()
				}
				return
			}
			if err != nil {
				next := a.finishReconnectFailure(t, reconnectErrorText(err, t.detail), attempt)
				if next > 0 {
					a.scheduleAutoReconnect(t, next)
				}
				return
			}
			a.finishReconnectSuccess(t, sess, dial, c, attempt)
		})
	}()
}

func (a *app) tabAlive(t *tab) bool {
	for _, x := range a.tabs.Peek() {
		if x == t {
			return true
		}
	}
	return false
}

// dialReconnect 组装参数（含跳板/转发）并拨号，后台 goroutine 调用。
func (a *app) dialReconnect(c store.Connection) (*sshconn.Session, sshconn.Config, error) {
	if a.reconnectDial != nil { // 单测注入假拨号
		return a.reconnectDial(c)
	}
	dial, err := a.resolveDial(c)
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

// reconnectErrorText 重连失败给横幅的人话，不弹窗打断。
func reconnectErrorText(err error, detail string) string {
	if errors.Is(err, knownhosts.ErrRejected) {
		return "已取消信任主机密钥。"
	}
	if errors.Is(err, knownhosts.ErrMismatch) {
		return "主机密钥变了，已拒绝连接。"
	}
	var de *dialError
	if errors.As(err, &de) {
		return de.body
	}
	_, human := connectError(err, detail)
	return human
}

// finishReconnectSuccess 新会话换进原标签：终端重建，文件/监控状态清掉重采。
func (a *app) finishReconnectSuccess(t *tab, sess *sshconn.Session, dial sshconn.Config, c store.Connection, attempt int) {
	gen := t.sessionGen + 1
	opts := a.termOptions()
	opts.ShellIntegration = true
	opts.Conn = sess
	opts.OnExit = func(int) { a.markExitedGen(t, gen) }
	opts.OnDirChange = func(dir string) {
		if t.sessionGen == gen {
			a.onTermDir(t, dir)
		}
	}
	a.wireTermKeys(t, &opts)
	term, err := terminal.New(opts)
	if err != nil {
		sess.Close()
		next := a.finishReconnectFailure(t, "终端起不来，详情在配置目录的 crash.log 里。", attempt)
		if next > 0 {
			a.scheduleAutoReconnect(t, next)
		}
		return
	}
	a.stopExtWatchers(t)
	if t.files != nil {
		t.files.Close()
		t.files = nil
	}
	if t.term != nil {
		t.term.Close() // 旧终端退出回调带旧 gen，不会误报断线
	}
	if t.sess != nil {
		t.sess.Close()
	}
	t.sessionGen = gen
	t.sess = sess
	t.term = term
	t.title = c.Name
	t.detail = fmt.Sprintf("%s@%s:%d", c.User, c.Host, c.Port)
	t.host = dial.Host
	t.forwards = sess.ForwardStatus()
	t.reconnects = attempt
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
		if !st.Active {
			errorDialogRaw("端口转发没起来", st.Rule.Describe()+" 没启动，SSH 连接不受影响。", st.Err)
		}
	}
}

// scheduleAutoReconnect 排一轮自动重连；计时期间手动重连/关标签/关设置都作废。
func (a *app) scheduleAutoReconnect(t *tab, attempt int) {
	if attempt <= 0 || attempt > maxAutoReconnects {
		return
	}
	t.ensureReconnectSignals()
	t.autoAttempt.Set(attempt)
	t.autoGen++
	gen := t.autoGen
	go func() {
		time.Sleep(autoReconnectDelay)
		mygo.RunOnMain(func() {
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
	return a.tabAlive(t) && t.autoGen == gen && t.exited.Peek() &&
		!t.reconnectingNow() && a.getSettings().AutoReconnect
}

// maybeReconnect 断线自动重连入口：开启才排第 1 次（已试次数接着数）。
func (a *app) maybeReconnect(t *tab) {
	cur := a.getSettings()
	if !cur.AutoReconnect || t.connID == "" || t.sess == nil || t.reconnects >= maxAutoReconnects {
		return
	}
	conn := a.cfg.Find(t.connID)
	if conn == nil || conn.Deleted {
		return
	}
	a.scheduleAutoReconnect(t, t.reconnects+1)
}

// disconnectBanner 终端卡片上方的红色断线横幅，正常连接时不占位。
func (a *app) disconnectBanner(t *tab) {
	ui.Show(func() bool { return t.exited.Get() }, func() {
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center),
			s.Gap(space5), s.Padding(space3, space5), s.Radius(radiusControl),
			s.Background(cDisconnectBg)).Role(ui.RoleStatus).Children(func() {
			ui.Text(func() string {
				auto := 0
				if t.autoAttempt != nil {
					auto = t.autoAttempt.Get()
				}
				reconnecting := t.reconnecting != nil && t.reconnecting.Get()
				errText := ""
				if t.reconnectErr != nil {
					errText = t.reconnectErr.Get()
				}
				return reconnectBannerText(reconnecting, auto, errText)
			}).Style(s.FontSize(textBody), s.TextColor(cWhite), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).
				Tooltip(func() string { return t.reconnectErrNow() })
			ui.Button(func() string {
				if t.reconnecting != nil && t.reconnecting.Get() {
					return "连接中…"
				}
				return "重新连接"
			}).Style(s.FontSize(textBody), s.Height(30), s.Padding(0, space5),
				s.Radius(radiusControl), s.NoShrink(true),
				s.Background(cWhite), s.TextColor(cDisconnectBg),
				s.BorderWidth(1), s.BorderColor(cWhite),
				s.Hover(s.Opacity(0.88)), s.Pressed(s.Opacity(0.76)),
				s.Disabled(s.Opacity(0.55), s.Cursor(s.CursorDefault))).
				Disabled(func() bool {
					return (t.reconnecting != nil && t.reconnecting.Get()) || !a.canReconnect(t)
				}).OnClick(func() { a.reconnectTab(t) })
		})
	})
}

// tabMenu 标签右键菜单：重新连接（断线才可用）/关闭标签。
func (a *app) tabMenu(m *ui.Menu, t *tab) {
	menuStyle(m)
	menuAdd(m, "重新连接", a.canReconnect(t), func() { a.reconnectTab(t) })
	m.Separator()
	menuAdd(m, "关闭标签", true, func() { a.closeTabUI(t) })
}
