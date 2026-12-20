// 终端查找：Ctrl+F 打开查找条，Ctrl+J 收起/展开底栏，框架 terminal.Search 高亮匹配并滚动定位。
package main

import (
	"fmt"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// wireTermKeys 给终端选项挂 Ctrl+F 拦截与查找状态回调，建终端前调用。
// Ctrl+F 被查找占用，不再发给 shell（原本是向前一字符，方向键可替代）。
func (a *app) wireTermKeys(t *tab, opts *terminal.Options) {
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		if mods == ui.Ctrl && key == ui.KeyF {
			a.openFind(t)
			return true
		}
		if mods == ui.Ctrl && key == ui.KeyJ {
			a.toggleBottom()
			return true
		}
		if key == ui.KeyF6 && mods == 0 {
			a.cycleFocus(1)
			return true
		}
		if key == ui.KeyF6 && mods == ui.Shift {
			a.cycleFocus(-1)
			return true
		}
		return false
	}
	opts.OnSearch = func(st terminal.SearchStatus) {
		if a.findTabID != t.id || !a.findOpen.Peek() {
			return
		}
		a.findStatus.Set(findStatusText(st, a.findQuery.Peek()))
	}
}

// findStatusText 查找条右侧计数文案。
func findStatusText(st terminal.SearchStatus, query string) string {
	if query == "" {
		return ""
	}
	if st.Total == 0 {
		if st.Searching {
			return "查找中…"
		}
		return "无匹配"
	}
	text := fmt.Sprintf("%d / %d", st.Selected, st.Total)
	if st.Searching {
		text += " …"
	}
	return text
}

// openFind 打开查找条并对当前标签开始查找（已有词就直接搜）。
func (a *app) openFind(t *tab) {
	if t == nil || t.term == nil {
		return
	}
	if a.findTabID != "" && a.findTabID != t.id {
		if old := a.tabByID(a.findTabID); old != nil && old.term != nil {
			old.term.EndSearch()
		}
	}
	a.findTabID = t.id
	a.findOpen.Set(true)
	a.runFind()
}

// closeFind 关查找条，清高亮。
func (a *app) closeFind() {
	if t := a.tabByID(a.findTabID); t != nil && t.term != nil {
		t.term.EndSearch()
	}
	a.findTabID = ""
	a.findOpen.Set(false)
	a.findStatus.Set("")
}

// runFind 按当前输入词在查找标签上搜，空词清高亮。
func (a *app) runFind() {
	t := a.tabByID(a.findTabID)
	if t == nil || t.term == nil {
		return
	}
	q := a.findQuery.Peek()
	if q == "" {
		t.term.EndSearch()
		a.findStatus.Set("")
		return
	}
	t.term.Search(q)
	a.findStatus.Set(findStatusText(t.term.SearchStatus(), q))
}

func (a *app) findStep(back bool) {
	t := a.tabByID(a.findTabID)
	if t == nil || t.term == nil {
		return
	}
	if back {
		t.term.SearchPrevious()
	} else {
		t.term.SearchNext()
	}
}

// retargetFind 切标签时查找跟过去：旧标签清高亮，新标签按原词搜。
func (a *app) retargetFind(id string) {
	if !a.findOpen.Peek() || a.findTabID == id {
		return
	}
	if old := a.tabByID(a.findTabID); old != nil && old.term != nil {
		old.term.EndSearch()
	}
	a.findTabID = id
	if id == "" {
		a.closeFind()
		return
	}
	a.runFind()
}

// findBar 查找条：输入、上一个、下一个、计数、关闭。Esc 关，回车下一个，
// Shift+回车上一个。
func (a *app) findBar() {
	ui.Show(a.findOpen, func() {
		ui.Row().Style(s.Padding(space3, space5), s.Gap(space3), s.Align(s.Center),
			s.Background(cToolbar), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cBorder)).Children(func() {
			ui.Icon(iconSized(iconSearch, 14)).Style(s.FontSize(textEmphasis), muted)
			in := ui.TextInput(a.findQuery).Placeholder("在终端里查找")
			in.Label("在终端里查找")
			in.OnChange(a.runFind)
			in.OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEscape && k.Mods == 0:
					a.closeFind()
					return true
				case k.Key == ui.KeyEnter:
					a.findStep(k.Mods&ui.Shift != 0)
					return true
				}
				return false
			})
			in.Style(inputStyle, s.Width(320), s.MinWidth(160), s.Shrink(1))
			in.Focus()
			ui.Text(func() string { return a.findStatus.Get() }).
				Style(muted, s.FontSize(textCaption), s.MinWidth(64), s.NoShrink(true)).Role(ui.RoleStatus)
			a.iconBtn(iconChevU, "上一个匹配", func() bool { return true },
				func() { a.findStep(true) })
			a.iconBtn(iconChevD, "下一个匹配", func() bool { return true },
				func() { a.findStep(false) })
			a.iconBtn(iconClose, "关闭查找", func() bool { return true }, a.closeFind)
		})
	})
}
