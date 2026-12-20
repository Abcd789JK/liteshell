// 命令栏：输入框 + 历史（上下键/历史按钮列表）+ 补全下拉（Tab/点击）。
// 历史存 exe 同目录 history.json，补全来源历史 > 快捷命令 > 常用词表。
package main

import (
	"strings"

	"github.com/Abcd789JK/liteshell/internal/cmdhist"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// commandBar 命令输入框（终端列底部，>_ 前缀），回车发到当前标签。
// 补全列表在输入框上方展开、终端让高，不被底部面板挡住。
func (a *app) commandBar() {
	// 独立圆角条：外层窗口底留白与终端卡片左右对齐，条内面板底+细边框。
	ui.Column().Style(s.Width(s.Fill), s.Padding(space2, space4, space4), s.Gap(space2),
		s.Background(cWindow)).Children(func() {
		ui.Dynamic(func() {
			list := a.cmdSuggest.Get()
			if len(list) == 0 {
				return
			}
			ui.Column().Style(s.Padding(space2), s.Gap(0), s.Background(cPanel),
				s.BorderWidth(1), s.BorderColor(cBorder), s.Radius(radiusControl),
				s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: s.RGBA(15, 23, 42, 0.12)})).Children(func() {
				for i, sug := range list {
					sug := sug
					style := s.Of(s.Direction(s.Horizontal), s.Height(28),
						s.Padding(0, 10), s.Gap(space4), s.Align(s.Center), s.Radius(radiusSmall),
						s.Cursor(s.CursorPointer), s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
					if i == 0 {
						style = s.Of(style, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
					}
					ui.Row().Style(style).Focusable().Role(ui.RoleButton).Label(sug).
						OnClick(func() { a.acceptSuggest(sug) }).
						Children(func() {
							ui.Text(sug).Style(mono, s.FontSize(textBody), s.TextColor(cText),
								s.Grow(1), s.MinWidth(0), s.MaxLines(1)).TooltipTruncated().Description(sug)
							if i == 0 {
								ui.Text("Tab").Style(muted, mono, s.FontSize(textCaption),
									s.NoShrink(true))
							}
						})
				}
			})
		})
		// 圆角条内只留输入框和发送；历史/断开/设置在条外右侧一行。
		ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Padding(6, space4), s.Gap(space4), s.Align(s.Center),
				s.Grow(1), s.MinWidth(0),
				s.Background(cPanel), s.BorderWidth(1), s.BorderColor(cBorder),
				s.Radius(radiusControl)).Children(func() {
				ui.Text(">_").Style(mono, s.FontSize(textBody),
					s.TextColor(cAccent), s.NoShrink(true))
				in := ui.TextInput(a.cmdInput).Placeholder("输入命令后回车发送至终端（如 ls -la 或 free -h）")
				in.Tooltip("回车发送，上下键翻历史，Tab 补全")
				in.OnSubmit(a.sendInput)
				in.OnChange(a.cmdTyped)
				in.OnTextKey(a.cmdKey)
				// 输入框融进圆角条：去自带边框底色，靠整条边框和光标定位。
				in.Style(inputStyle, s.Grow(1), s.MinWidth(0), mono,
					s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0, space2))
				in.Label("命令输入")
				in.Ref(&a.cmdInputEl)
				ui.Button("").Style(btnPrimary, s.Gap(space2), s.Padding(0, space5)).
					Label("发送").Disabled(func() bool { return a.activeTab.Get() == "" }).
					OnClick(a.sendInput).Children(func() {
					ui.Icon(iconSized(iconEnter, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cWhite))
					ui.Text("发送").Style(s.FontSize(textBody), s.TextColor(cWhite), s.MaxLines(1))
				})
			})
			a.historyButton()
			// 断开/重连紧跟历史之后，作用于当前标签；设置齿轮最后。
			a.connToggleBtn()
			a.iconBtn(iconGear, "设置", func() bool { return true }, a.openSettings)
		})
	})
}

// historyButton 命令框外右侧的历史按钮：点开在命令框上方弹出最近命令，
// 点一条只填入不发送；点列表外或 Esc 关闭（Popover 自带）。
func (a *app) historyButton() {
	btnEl := ui.Button("").Style(btn, s.Gap(space2)).Label("历史").OnClick(func() {
		if !a.cmdHistOpen.Peek() {
			a.cmdSuggest.Set(nil) // 历史列表和补全下拉不叠着出
			a.cmdSuggestOff = true
		}
		a.cmdHistOpen.Set(!a.cmdHistOpen.Peek())
	}).Children(func() {
		ui.Icon(iconSized(iconHistory, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cMuted))
		ui.Text("历史").Style(s.FontSize(textBody), s.TextColor(cText), s.MaxLines(1))
	})
	ui.Popover(btnEl, a.cmdHistOpen, func(panel ui.Element) {
		panel.Style(popoverPanel, s.Width(380), s.MaxHeight(320), s.Padding(space2), s.Gap(0))
		var list []string
		if a.cmdHist != nil {
			list = recentHistory(a.cmdHist.List(), 15)
		}
		if len(list) == 0 {
			ui.Text("暂无历史").Style(muted, s.FontSize(textBody), s.Padding(8, 10))
			return
		}
		for _, cmd := range list {
			cmd := cmd
			ui.Row().Style(s.Direction(s.Horizontal), s.Height(28),
				s.Padding(0, 10), s.Align(s.Center), s.Radius(radiusSmall),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed))).
				Focusable().Role(ui.RoleButton).Label(cmd).
				OnClick(func() { a.pickHistory(cmd) }).
				Children(func() {
					ui.Text(cmd).Style(mono, s.FontSize(textBody), s.TextColor(cText),
						s.Grow(1), s.MinWidth(0), s.MaxLines(1)).TooltipTruncated().Description(cmd)
				})
		}
	}, ui.Placement{Side: ui.SideTop, Align: s.End, Offset: 6})
}

// recentHistory 最近用过的在前、去重，最多 limit 条。入参已是最新在前。
func recentHistory(list []string, limit int) []string {
	seen := map[string]bool{}
	out := make([]string, 0, limit)
	for _, c := range list {
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
		if len(out) == limit {
			break
		}
	}
	return out
}

// pickHistory 历史选中填入命令框并聚焦，不发送，用户改完自己回车。
func (a *app) pickHistory(cmd string) {
	a.cmdInput.Set(cmd)
	a.cmdNav = nil
	a.cmdSuggestOff = true
	a.cmdSuggest.Set(nil)
	a.cmdHistOpen.Set(false)
	a.cmdInputEl.Focus()
}

// cmdTyped 用户输入变化：重置历史导航，刷新补全。
func (a *app) cmdTyped() {
	a.cmdNav = nil
	a.cmdSuggestOff = false
	a.refreshSuggest()
}

// refreshSuggest 按当前输入算补全列表。
func (a *app) refreshSuggest() {
	if a.cmdSuggestOff {
		a.cmdSuggest.Set(nil)
		return
	}
	var hist, quick []string
	if a.cmdHist != nil {
		hist = a.cmdHist.List()
	}
	for _, g := range a.cmdGroupsSig.Peek() {
		for _, c := range g.Commands {
			quick = append(quick, c.Command)
		}
	}
	a.cmdSuggest.Set(cmdhist.Suggest(a.cmdInput.Peek(), hist, quick, 8))
}

// acceptSuggest 补全选中项填进输入框，再按新文本刷新候选。
func (a *app) acceptSuggest(sug string) {
	a.cmdInput.Set(sug)
	a.cmdNav = nil
	a.cmdSuggestOff = false
	a.refreshSuggest()
}

// cmdKey 命令框按键：上下翻历史，Tab 补全第一项，Esc 关补全。
func (a *app) cmdKey(k ui.TextKey) bool {
	switch {
	case k.Key == ui.KeyUp && k.Mods == 0:
		return a.cmdHistoryStep(true)
	case k.Key == ui.KeyDown && k.Mods == 0:
		return a.cmdHistoryStep(false)
	case k.Key == ui.KeyTab && k.Mods == 0:
		list := a.cmdSuggest.Peek()
		if len(list) == 0 || list[0] == strings.TrimSpace(a.cmdInput.Peek()) {
			return false
		}
		a.acceptSuggest(list[0])
		return true
	case k.Key == ui.KeyEscape && k.Mods == 0:
		if len(a.cmdSuggest.Peek()) > 0 {
			a.cmdSuggestOff = true
			a.cmdSuggest.Set(nil)
			return true
		}
	}
	return false
}

// cmdHistoryStep 上下键翻历史，翻的时候不弹补全。
func (a *app) cmdHistoryStep(up bool) bool {
	if a.cmdHist == nil {
		return false
	}
	if a.cmdNav == nil {
		a.cmdNav = cmdhist.NewNavigator(a.cmdHist.List())
	}
	var text string
	var ok bool
	if up {
		text, ok = a.cmdNav.Up(a.cmdInput.Peek())
	} else {
		text, ok = a.cmdNav.Down()
	}
	if !ok {
		return false
	}
	a.cmdInput.Set(text)
	a.cmdSuggestOff = true
	a.cmdSuggest.Set(nil)
	return true
}

func (a *app) sendInput() {
	cmd := strings.TrimSpace(a.cmdInput.Peek())
	if cmd == "" {
		return
	}
	a.cmdInput.Set("")
	a.cmdNav = nil
	a.cmdSuggest.Set(nil)
	if a.active() != nil && a.cmdHist != nil {
		_ = a.cmdHist.Add(cmd) // 落盘失败不挡发送，下次启动少一条
	}
	a.sendToActive(cmd)
}
