// 自定义苹果风格弹窗：替代框架原生 Message/Error 对话框。
// 每个窗口一个 alertCenter，请求排队逐个显示；阻塞确认走 result 通道。
// 文件选择/保存（Dialog.Open/Save）和系统通知仍是系统原生，无法自定义。
package app

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type alertKind int

const (
	alertError alertKind = iota
	alertConfirm
	alertHostKey  // 首次连接：完整指纹 + 复制 + 信任
	alertMismatch // 指纹变更：红色警示，旧/新指纹
)

type alertButton struct {
	label   string
	primary bool
	danger  bool
}

type alertReq struct {
	kind    alertKind
	title   string
	body    string
	detail  string
	fp      string
	oldFP   string
	buttons []alertButton
	result  chan int    // nil 为非阻塞（错误提示）
	done    atomic.Bool // mount 的 Effect 锁外读，finish/cancelAll 锁内写
}

type alertCenter struct {
	mu      sync.Mutex
	queue   []*alertReq
	current *alertReq
	closed  bool // 窗口已关：ask 立即回取消，错误弹窗直接丢弃
	open    *ui.Signal[bool]
	ver     *ui.Signal[int]
	onShow  func() // 弹窗显示前把所属窗口提到前面，免得被其他窗口挡住
}

func newAlertCenter() *alertCenter {
	return &alertCenter{open: ui.NewSignal(false), ver: ui.NewSignal(0)}
}

// currentApp 供 recoverPanic 等无 app 上下文处弹错误；没有时退回原生。
var currentApp atomic.Pointer[app]

// errHuman 原始错误类弹窗的通用人话正文，原始错误单独成块。
const errHuman = "操作没完成，可以重试一次；还不行，复制下面的原始错误排查。"

// errorDialog 非阻塞错误弹窗（主窗口），body 是人话正文。
func errorDialog(title, body string) {
	if a := currentApp.Load(); a != nil {
		a.alertsMain.error(title, body)
		return
	}
	mygo.Dialog.Error(title, body)
}

// errorDialogRaw 人话正文 + 原始错误块（带复制）。
func errorDialogRaw(title, body, raw string) {
	if a := currentApp.Load(); a != nil {
		a.alertsMain.errorRaw(title, body, raw)
		return
	}
	mygo.Dialog.Error(title, body+"\n原始错误："+raw)
}

// error 错误弹窗：正文说人话（什么错了、怎么办）。
func (c *alertCenter) error(title, body string) {
	c.enqueue(&alertReq{kind: alertError, title: title, body: body,
		buttons: []alertButton{{label: "知道了", primary: true}}})
}

// errorRaw 人话正文 + 原始错误单独成块带复制，不甩一脸英文报错。
func (c *alertCenter) errorRaw(title, body, raw string) {
	c.enqueue(&alertReq{kind: alertError, title: title, body: body, detail: raw,
		buttons: []alertButton{{label: "知道了", primary: true}}})
}

// ask 阻塞等用户点按钮，返回按钮下标；Esc/点外关闭返回 0。
// 窗口已关（cancelAll）立即回 0，不挂住调用 goroutine。
func (c *alertCenter) ask(req *alertReq) int {
	req.result = make(chan int, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0
	}
	c.queue = append(c.queue, req)
	c.mu.Unlock()
	runOnMain(c.pump)
	return <-req.result
}

// cancelAll 关窗收尾：当前与排队的弹窗全部回取消值（按钮 0），
// 之后 ask 立即回 0、错误弹窗丢弃，阻塞 goroutine 不再挂住。
func (c *alertCenter) cancelAll() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	var reqs []*alertReq
	if c.current != nil && !c.current.done.Load() {
		c.current.done.Store(true)
		reqs = append(reqs, c.current)
	}
	for _, req := range c.queue {
		if !req.done.Load() {
			req.done.Store(true)
			reqs = append(reqs, req)
		}
	}
	c.current, c.queue = nil, nil
	c.mu.Unlock()
	c.open.Set(false)
	for _, req := range reqs {
		if req.result != nil {
			req.result <- 0
		}
	}
}

// reset 次级窗口关闭后复位：cancelAll 已把在途请求回取消，
// 清掉 closed/队列，窗口重开后弹窗中心还能用（不永久关死）。
func (c *alertCenter) reset() {
	c.mu.Lock()
	c.closed = false
	c.current, c.queue = nil, nil
	c.mu.Unlock()
	c.open.Set(false)
}

func (c *alertCenter) enqueue(req *alertReq) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		if req.result != nil {
			req.result <- 0
		}
		return
	}
	c.queue = append(c.queue, req)
	c.mu.Unlock()
	runOnMain(c.pump)
}

// pump 主线程：没在显示的就取队首显示。
func (c *alertCenter) pump() {
	c.mu.Lock()
	if c.closed || c.current != nil || len(c.queue) == 0 {
		c.mu.Unlock()
		return
	}
	c.current = c.queue[0]
	c.queue = c.queue[1:]
	c.mu.Unlock()
	if c.onShow != nil {
		c.onShow()
	}
	c.ver.Set(c.ver.Peek() + 1)
	c.open.Set(true)
}

// finish 关闭当前弹窗并回结果，再显示下一个。主线程调用。
func (c *alertCenter) finish(idx int) {
	c.mu.Lock()
	req := c.current
	if req == nil || req.done.Load() {
		c.mu.Unlock()
		return
	}
	req.done.Store(true)
	c.current = nil
	c.mu.Unlock()
	c.open.Set(false)
	if req.result != nil {
		req.result <- idx
	}
	c.pump()
}

// mount 挂到某个窗口的 view 里。
func (c *alertCenter) mount() {
	// Esc/点外把 open 关掉时当取消（按钮 0）。
	ui.Effect(func() {
		if !c.open.Get() {
			c.mu.Lock()
			req := c.current
			c.mu.Unlock()
			if req != nil && !req.done.Load() {
				c.finish(0)
			}
		}
	})
	ui.Dialog(c.open, func(panel ui.Element) {
		c.ver.Get()
		c.mu.Lock()
		req := c.current
		c.mu.Unlock()
		if req == nil {
			return
		}
		width := float32(dlgM)
		if req.kind == alertHostKey || req.kind == alertMismatch {
			width = dlgL
		}
		panel.Style(dlgPanel, s.Width(width), s.MaxWidth(520))
		if req.kind == alertMismatch {
			ui.Text("⚠ "+req.title).Style(dlgTitle, s.TextColor(cRed))
		} else {
			ui.Text(req.title).Style(dlgTitle)
		}
		if req.body != "" {
			ui.Text(req.body).Style(bodyText)
		}
		switch req.kind {
		case alertHostKey:
			fpBox("主机密钥指纹", req.fp)
		case alertMismatch:
			fpBox("保存的指纹", req.oldFP)
			fpBox("现在的指纹", req.fp)
		}
		if req.detail != "" {
			if req.kind == alertError {
				// 原始错误块：等宽小字 + 复制按钮，和正文分开。
				ui.Column().Style(s.Gap(space3)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(space4)).Children(func() {
						ui.Text("原始错误").Style(s.FontSize(textCaption), s.TextColor(cMuted))
						ui.Spacer()
						copyBtn(req.detail)
					})
					ui.Text(req.detail).Style(mono, s.FontSize(textCaption), s.TextColor(cMuted),
						s.Background(cWindow), s.BorderWidth(1), s.BorderColor(cBorder),
						s.Radius(radiusControl), s.Padding(10, 12))
				})
			} else {
				ui.Text(req.detail).Style(smallText, s.FontSize(textBody))
			}
		}
		dlgFooter(func() {
			for i, b := range req.buttons {
				i, b := i, b
				style := dlgBtn
				if b.danger {
					style = dlgBtnDanger
				} else if b.primary && len(req.buttons) > 1 {
					style = dlgBtnPrimary
				}
				// 初始焦点给第一个按钮（取消/知道了），不落在「复制」上。
				btnEl := ui.Button(b.label).Style(style).OnClick(func() { c.finish(i) })
				if i == 0 {
					btnEl.AutoFocus()
				}
			}
		})
	})
}

// fpBox 指纹完整显示：等宽、自动换行不截断，带复制按钮。
func fpBox(label, fp string) {
	ui.Column().Style(s.Gap(space3)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(space4)).Children(func() {
			ui.Text(label).Style(s.FontSize(textCaption), s.TextColor(cMuted))
			ui.Spacer()
			copyBtn(fp)
		})
		ui.Text(fp).Style(mono, s.FontSize(textCaption), s.TextColor(cText),
			s.Background(cWindow), s.BorderWidth(1), s.BorderColor(cBorder),
			s.Radius(radiusControl), s.Padding(10, 12))
	})
}

// copyBtn 小描边复制按钮，点击后短暂变「已复制」。
func copyBtn(text string) {
	copied := ui.NewSignal(false)
	ui.Row().Style(btn, s.Direction(s.Horizontal), s.Height(26), s.Padding(0, space4),
		s.Gap(space2), s.Align(s.Center), s.Cursor(s.CursorPointer)).
		Focusable().Role(ui.RoleButton).Label("复制").
		OnClick(func() {
			mygo.Clipboard.WriteText(text)
			copied.Set(true)
			time.AfterFunc(1500*time.Millisecond, func() {
				mygo.RunOnMain(func() { copied.Set(false) })
			})
		}).
		Children(func() {
			ui.Dynamic(func() {
				if copied.Get() {
					ui.Icon(iconSized(iconCheck, 13)).Style(s.FontSize(textCaption), s.TextColor(cGreen))
					ui.Text("已复制").Style(s.FontSize(textCaption), s.TextColor(cGreen))
				} else {
					ui.Icon(iconSized(iconCopy, 13)).Style(s.FontSize(textCaption), s.TextColor(cMuted))
					ui.Text("复制").Style(s.FontSize(textCaption), s.TextColor(cText))
				}
			})
		})
}

// dlgHeader 弹窗标题栏：标题（可带副标题）+ 右侧关闭钮 + 底部分割线。
func (a *app) dlgHeader(title, subtitle string, close func()) {
	ui.Row().Style(s.Align(s.Center), s.Padding(0, 0, space4, 0),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(dlgTitle)
			if subtitle != "" {
				ui.Text(subtitle).Style(smallText)
			}
		})
		a.iconBtn(iconClose, "关闭", func() bool { return true }, close)
	})
}

// dlgField 弹窗字段：标签上方左对齐小字，和连接表单同规格。
func dlgField(label string, build func()) {
	ui.Column().Style(s.Gap(space2), s.MinWidth(0)).Children(func() {
		ui.Text(label).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
		build()
	})
}

// dlgFooter 弹窗底部按钮区：顶部分割线，按钮右对齐。
func dlgFooter(build func()) {
	ui.Row().Style(s.Gap(space4), s.Align(s.Center), s.Padding(space4, 0, 0, 0),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(cDivider)).Children(func() {
		ui.Spacer()
		build()
	})
}

// alertDialog 自定义确认框（替代 ui.AlertDialog），信号驱动、按钮回调。
func alertDialog(open *ui.Signal[bool], title string, msg func() string, buttons ...ui.AlertButton) {
	ui.Dialog(open, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM), s.MaxWidth(480))
		ui.Text(title).Style(dlgTitle)
		if m := msg(); m != "" {
			ui.Text(m).Style(bodyText)
		}
		dlgFooter(func() {
			for i, b := range buttons {
				b := b
				style := dlgBtn
				if b.Destructive {
					style = dlgBtnDanger
				} else if i == len(buttons)-1 && len(buttons) > 1 {
					style = dlgBtnPrimary
				}
				btnEl := ui.Button(b.Label).Style(style)
				if i == 0 {
					btnEl.AutoFocus()
				}
				btnEl.OnClick(func() {
					open.Set(false)
					if b.OnClick != nil {
						b.OnClick()
					}
				})
			}
		})
	})
}
