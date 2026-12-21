// 端口转发规则编辑：列表、编辑弹窗与校验。
package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/store"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var fwdTypeOptions = func() *ui.Signal[[]string] {
	s := ui.NewSignalFunc[[]string](nil, nil)
	s.Set([]string{store.ForwardLocal, store.ForwardRemote, store.ForwardDynamic})
	return s
}()

func fwdTypeLabel(v string) string {
	switch v {
	case store.ForwardRemote:
		return "远程"
	case store.ForwardDynamic:
		return "动态"
	}
	return "本地"
}

// parseFwdEdit 解析隧道弹窗输入，返回规则、出错字段名和错误。
func parseFwdEdit(typ, listenAddr, listenPort, targetAddr, targetPort string, enabled bool) (store.ForwardRule, string, error) {
	r := store.ForwardRule{Type: typ, ListenAddr: strings.TrimSpace(listenAddr),
		TargetAddr: strings.TrimSpace(targetAddr), Disabled: !enabled}
	if r.ListenAddr == "" {
		r.ListenAddr = "127.0.0.1"
	}
	lp, err := strconv.Atoi(strings.TrimSpace(listenPort))
	if err != nil {
		return r, "监听端口", errors.New("监听端口要填数字。")
	}
	r.ListenPort = lp
	if typ != store.ForwardDynamic {
		tp, err := strconv.Atoi(strings.TrimSpace(targetPort))
		if err != nil {
			return r, "目标端口", errors.New("目标端口要填数字。")
		}
		r.TargetPort = tp
	}
	if err := r.Validate(); err != nil {
		field := "监听端口"
		switch {
		case strings.Contains(err.Error(), "目标地址"):
			field = "目标地址"
		case strings.Contains(err.Error(), "目标端口"):
			field = "目标端口"
		case strings.Contains(err.Error(), "类型"):
			field = "类型"
		}
		return r, field, errors.New(err.Error() + "。")
	}
	return r, "", nil
}

// fwdListenText 表格监听列：地址:端口，空地址按 127.0.0.1。
func fwdListenText(r store.ForwardRule) string {
	addr := r.ListenAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	return addr + ":" + strconv.Itoa(r.ListenPort)
}

// fwdTargetText 表格转发到列，动态是 SOCKS 代理。
func fwdTargetText(r store.ForwardRule) string {
	if r.Type == store.ForwardDynamic {
		return "SOCKS 代理"
	}
	return r.TargetAddr + ":" + strconv.Itoa(r.TargetPort)
}

// formJumpLabel 跳板下拉显示名。

func (a *app) clickFwdRow(i int) {
	now := time.Now()
	id := "fwd:" + strconv.Itoa(i)
	double := a.lastClickID == id && now.Sub(a.lastClickAt) < 400*time.Millisecond
	a.lastClickID, a.lastClickAt = id, now
	a.fwdSel.Set(i)
	if double {
		a.openFwdEdit(i)
	}
}

// fwdCheck 表格启用勾选框，点按切换规则启用状态。
func (a *app) fwdCheck(i int, r store.ForwardRule) {
	enabled := !r.Disabled
	ui.Row().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(radiusSmall), s.BorderWidth(1), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			if enabled {
				return s.Of(s.Background(cAccentBtn), s.BorderColor(cAccentBtn))
			}
			return s.Of(s.Background(cPanel), s.BorderColor(cBorderStrong))
		})).Focusable().Role(ui.RoleCheckBox).Label("启用").Checked(enabled).
		OnClick(func() {
			if i < len(a.fwdRules) {
				a.fwdRules[i].Disabled = enabled
				a.fwdSel.Set(i)
				a.fwdVer.Set(a.fwdVer.Peek() + 1)
			}
		}).Children(func() {
		if enabled {
			ui.Icon(iconSized(iconCheck, 12)).Style(s.FontSize(12), s.TextColor(cWhite))
		}
	})
}

// openFwdEdit 打开添加（idx=-1）或编辑隧道弹窗。
func (a *app) openFwdEdit(idx int) {
	a.fwdEditIdx = idx
	a.fwdEditErr.Set("")
	r := store.ForwardRule{Type: store.ForwardLocal, ListenAddr: "127.0.0.1"}
	if idx >= 0 && idx < len(a.fwdRules) {
		r = a.fwdRules[idx]
	}
	port := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	addr := r.ListenAddr
	if addr == "" {
		addr = "127.0.0.1"
	}
	a.eFwdType.Set(r.Type)
	a.eFwdListenAddr.Set(addr)
	a.eFwdListenPort.Set(port(r.ListenPort))
	a.eFwdTargetAddr.Set(r.TargetAddr)
	a.eFwdTargetPort.Set(port(r.TargetPort))
	a.eFwdEnabled.Set(!r.Disabled)
	a.fwdEditOpen.Set(true)
}

// saveFwdEdit 校验弹窗输入，过了写回表格并关闭。
func (a *app) saveFwdEdit() {
	r, field, err := parseFwdEdit(a.eFwdType.Peek(), a.eFwdListenAddr.Peek(),
		a.eFwdListenPort.Peek(), a.eFwdTargetAddr.Peek(), a.eFwdTargetPort.Peek(),
		a.eFwdEnabled.Peek())
	if err != nil {
		a.fwdEditErr.Set(err.Error())
		a.fwdEditEls[field].Focus()
		return
	}
	if a.fwdEditIdx >= 0 && a.fwdEditIdx < len(a.fwdRules) {
		a.fwdRules[a.fwdEditIdx] = r
		a.fwdSel.Set(a.fwdEditIdx)
	} else {
		a.fwdRules = append(a.fwdRules, r)
		a.fwdSel.Set(len(a.fwdRules) - 1)
	}
	a.fwdVer.Set(a.fwdVer.Peek() + 1)
	a.fwdEditOpen.Set(false)
}

// fwdEditDialog 添加/编辑隧道弹窗，挂在连接表单同窗口。
func (a *app) fwdEditDialog() {
	// 标签上方左对齐小字，和连接表单同规格。
	fieldCol := func(label string, col s.Attr, build func()) {
		ui.Column().Style(s.Gap(space2), s.MinWidth(0), col).Children(func() {
			ui.Text(label).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
			build()
		})
	}
	pair := func(build func()) {
		ui.Row().Style(s.Gap(space4), s.Align(s.Start)).Children(build)
	}
	ui.Dialog(a.fwdEditOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgL), s.MaxWidth(s.Percent(94)))
		title := "添加隧道"
		if a.fwdEditIdx >= 0 {
			title = "编辑隧道"
		}
		a.dlgHeader(title, "", func() { a.fwdEditOpen.Set(false) })
		pair(func() {
			fieldCol("类型", s.Grow(1), func() {
				a.fwdEditEls["类型"] = ui.SelectNamed(a.eFwdType, fwdTypeOptions, fwdTypeLabel).
					Label("转发类型").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
			})
			// 占位与端口列同宽 180，类型下拉右边缘和监听地址对齐。
			ui.Box().Style(s.Width(180), s.NoShrink(true))
		})
		pair(func() {
			fieldCol("监听地址", s.Grow(1), func() {
				a.fwdEditEls["监听地址"] = ui.TextInput(a.eFwdListenAddr).Placeholder("127.0.0.1").
					Label("监听地址").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
			})
			// 端口定宽靠右，和连接表单端口同规格。
			fieldCol("监听端口", s.Of(s.Width(180), s.NoShrink(true)), func() {
				a.fwdEditEls["监听端口"] = ui.TextInput(a.eFwdListenPort).Placeholder("比如 8080").
					Label("监听端口").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
			})
		})
		ui.Show(func() bool { return a.eFwdType.Get() != store.ForwardDynamic }, func() {
			pair(func() {
				fieldCol("目标主机", s.Grow(1), func() {
					a.fwdEditEls["目标地址"] = ui.TextInput(a.eFwdTargetAddr).Placeholder("目标主机").
						Label("目标地址").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
				})
				fieldCol("目标端口", s.Of(s.Width(180), s.NoShrink(true)), func() {
					a.fwdEditEls["目标端口"] = ui.TextInput(a.eFwdTargetPort).Placeholder("比如 80").
						Label("目标端口").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0), mono)
				})
			})
		}, func() {
			ui.Text("动态隧道在本机开 SOCKS 代理，不用填目标。").Style(smallText)
		})
		ui.Checkbox(a.eFwdEnabled, "连接时启动这条隧道").
			Style(s.FontSize(textBody), s.TextColor(cText))
		ui.Show(func() bool { return a.fwdEditErr.Get() != "" }, func() {
			ui.Text(func() string { return a.fwdEditErr.Get() }).
				Style(s.FontSize(textBody), s.TextColor(cRed))
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.fwdEditOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveFwdEdit)
		})
	})
}
