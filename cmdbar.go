// 命令栏：输入框 + 历史（上下键/历史按钮列表）+ 补全下拉（Tab/点击）。
// 历史存 exe 同目录 history.json，补全来源历史 > 快捷命令 > 常用词表。
package main

import (
	"strings"

	"github.com/Abcd789JK/liteshell/internal/cmdhist"
	"github.com/Abcd789JK/liteshell/internal/termscheme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// cmdPalette 命令区配色：跟终端配色走，命令区像终端的延伸。
type cmdPalette struct {
	bg, pill, border, hover s.Color // 区底、胶囊/次按钮底、细边、悬停底
	fg, muted, cursor       s.Color // 文字、次要文字、>_ 前缀
	green, red, blue        s.Color // 断开/重连状态图标，取配色 ANSI 色
}

// cmdColors 按当前终端配色算命令区颜色：区底同终端背景，胶囊深一档，
// 文字取配色前景；浅色配色时胶囊只压一点，不会出现黑一块。
func (a *app) cmdColors() cmdPalette {
	a.setVer.Get() // 配色变了命令区跟着变
	sch := termscheme.Lookup(a.effectiveScheme(a.getSettings()))
	bg, fg := s.Hex(sch.Background), s.Hex(sch.Foreground)
	dark := 0.2126*float32(bg.R)+0.7152*float32(bg.G)+0.0722*float32(bg.B) < 128
	pillT := float32(0.07)
	if dark {
		pillT = 0.38
	}
	return cmdPalette{
		bg: bg, pill: mixColor(bg, s.Hex("#000000"), pillT),
		border: mixColor(bg, fg, 0.18), hover: mixColor(bg, fg, 0.12),
		fg: fg, muted: mixColor(bg, fg, 0.55), cursor: s.Hex(sch.Cursor),
		green: s.Hex(sch.Palette[2]), red: s.Hex(sch.Palette[1]), blue: s.Hex(sch.Palette[4]),
	}
}

// mixColor 两色按 t（0~1，偏向 b）混合。
func mixColor(a, b s.Color, t float32) s.Color {
	mix := func(x, y uint8) uint8 { return uint8(float32(x) + (float32(y)-float32(x))*t + 0.5) }
	return s.RGB(mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B))
}

// commandBar 命令输入框（终端列底部，>_ 前缀），回车发到当前标签。
// 补全列表在输入框上方展开、终端让高，不被底部面板挡住。
func (a *app) commandBar() {
	pal := a.cmdColors()
	// 融合版：区底与终端同色，输入胶囊深一档浮在里面，整区高 40
	//（上留 2、胶囊 32、下留 6；上方同色不用多留，下方与底栏隔开）。
	// 补全列表在命令区上方，左右留 12 与胶囊对齐。
	ui.Column().Style(s.Width(s.Fill), s.Gap(space2), s.Background(pal.bg)).Children(func() {
		ui.Dynamic(func() {
			list := a.cmdSuggest.Get()
			if len(list) == 0 {
				return
			}
			ui.Column().Style(s.Margin(0, space5, 0, space5), s.Padding(space2), s.Gap(0), s.Background(cPanel),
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
		// 输入胶囊、发送、历史、断开、设置同一行，控件同高 28，上下留白各 6 肉眼对称。
		ui.Row().Style(s.Padding(space3, space5, space3, space5), s.Gap(space4), s.Align(s.Center)).Children(func() {
			// 点胶囊任意处（含 >_ 和留白）都聚焦输入框。
			ui.Row().Style(s.Height(28), s.Padding(0, space5), s.Gap(space4), s.Align(s.Center),
				s.Grow(1), s.MinWidth(0), s.Background(pal.pill),
				s.BorderWidth(1), s.BorderColor(pal.border), s.Radius(14)).
				OnClick(func() { a.cmdInputEl.Focus() }).Children(func() {
				ui.Text(">_").Style(mono, s.FontSize(textBody),
					s.TextColor(pal.cursor), s.NoShrink(true))
				in := ui.TextInput(a.cmdInput).Placeholder("输入命令后回车发送至终端（如 ls -la 或 free -h）")
				in.Tooltip("回车发送，上下键翻历史，Tab 补全")
				in.OnSubmit(a.sendInput)
				in.OnChange(a.cmdTyped)
				in.OnTextKey(a.cmdKey)
				// 输入框去自带边框底色，融进胶囊，靠 >_ 前缀和光标定位。
				// 光标与占位文字默认取应用主题色，深色胶囊上会看不见，必须跟配色走。
				in.Style(inputStyle, s.Grow(1), s.MinWidth(0), mono, s.TextColor(pal.fg),
					s.CaretColor(pal.fg), s.PlaceholderColor(pal.muted),
					s.Background(s.Transparent), s.BorderWidth(0), s.Padding(0, space2))
				in.Label("命令输入")
				in.Ref(&a.cmdInputEl)
			})
			ui.Button("").Style(btnPrimary, s.Height(28), s.Radius(14), s.Gap(space2), s.Padding(0, space5)).
				Label("发送").Disabled(func() bool { return a.activeTab.Get() == "" }).
				OnClick(a.sendInput).Children(func() {
				ui.Icon(iconSized(iconEnter, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cWhite))
				ui.Text("发送").Style(s.FontSize(textBody), s.TextColor(cWhite), s.MaxLines(1))
			})
			a.historyButton(pal)
			// 断开/重连紧跟历史之后，作用于当前标签；设置齿轮最后。
			a.connToggleBtn(pal)
			ui.Row().Style(toolBtn, s.Width(28), s.Height(28), s.Radius(14), s.TextColor(pal.muted),
				s.Hover(s.Background(pal.hover), s.TextColor(pal.fg)),
				s.Pressed(s.Background(pal.hover), s.TextColor(pal.fg)),
				s.Focused(s.Background(pal.hover), s.TextColor(pal.fg))).
				Focusable().Role(ui.RoleButton).Label("设置").Tooltip("设置").
				OnClick(a.openSettings).Children(func() {
				ui.Icon(iconSized(iconGear, 15)).Style(s.FontSize(textTitle))
			})
		})
	})
}

// historyButton 命令框外右侧的历史按钮：点开在命令框上方弹出最近命令，
// 点一条只填入不发送；点列表外或 Esc 关闭（Popover 自带）。
func (a *app) historyButton(pal cmdPalette) {
	btnEl := ui.Button("").Style(btn, s.Height(28), s.Radius(14), s.Gap(space2),
		s.Background(pal.pill), s.BorderColor(pal.border), s.TextColor(pal.fg),
		s.Hover(s.Background(pal.hover), s.BorderColor(pal.border)),
		s.Pressed(s.Background(pal.hover))).Label("历史").OnClick(func() {
		if !a.cmdHistOpen.Peek() {
			a.cmdSuggest.Set(nil) // 历史列表和补全下拉不叠着出
			a.cmdSuggestOff = true
		}
		a.cmdHistOpen.Set(!a.cmdHistOpen.Peek())
	}).Children(func() {
		ui.Icon(iconSized(iconHistory, 14)).Style(s.FontSize(textEmphasis), s.TextColor(pal.muted))
		ui.Text("历史").Style(s.FontSize(textBody), s.TextColor(pal.fg), s.MaxLines(1))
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
