// 连接管理：独立窗口，工具栏 + 五列表格（名称/主机/端口/用户名/备注），
// 文件夹可展开收起；没开标签时主区域是快速连接列表。
// 样式：浅灰底白面板、细边框、单强调色、行高 24。
package app

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// menuIcon 把图标 SVG 转右键菜单图标，失败就无图标。
func menuIcon(icon *ui.SVG) *mygo.MenuIcon {
	mi, err := mygo.NewMenuIconSVG(icon, true)
	if err != nil {
		return nil
	}
	return mi
}

var (
	miConnect  = menuIcon(iconConnect)
	miEdit     = menuIcon(iconRename)
	miCopy     = menuIcon(iconCopy)
	miTrash    = menuIcon(iconTrash)
	miRestore  = menuIcon(iconRestore)
	miFolder   = menuIcon(iconFolder)
	miPlus     = menuIcon(iconPlus)
	miPaste    = menuIcon(iconPaste)
	miPackage  = menuIcon(iconPackage)
	miLock     = menuIcon(iconLock)
	miOpen     = menuIcon(iconFolderOpen)
	miDownload = menuIcon(iconDownload)
	miUpload   = menuIcon(iconUpload)
	miRefresh  = menuIcon(iconRefresh)
	miBack     = menuIcon(iconBack)
	miForward  = menuIcon(iconForward)
	miNewFile  = menuIcon(iconNewFile)
	miNewDir   = menuIcon(iconNewDir)
)

// openConnWindow 打开（或聚焦）连接管理窗口，主线程调用。
func (a *app) openConnWindow() {
	if a.connWin != nil && !a.connWin.IsDestroyed() {
		a.connWin.Focus()
		return
	}
	a.connCloseAfter.Set(a.getSettings().CloseConnAfterConnect())
	win := mygo.NewWindow(mygo.WindowOptions{
		BackgroundColor: windowBG,
		Title:           "连接管理", Width: 980, Height: 790,
		MinWidth: 860, MinHeight: 460,
		Content: ui.View(a.connWindowView),
	})
	setWindowIcon(win)
	a.connWin = win
	win.OnClosed(func() {
		if a.alertsConn != nil {
			a.alertsConn.cancelAll()
			a.alertsConn.reset()
		}
		if a.connWin == win {
			a.connWin = nil
		}
	})
}

// closeConnWindow 关掉管理窗口（勾了「连接后关闭窗口」时，发起连接就关，见 connect）。
func (a *app) closeConnWindow() {
	if a.connWin != nil && !a.connWin.IsDestroyed() {
		a.connWin.Destroy()
	}
	a.connWin = nil
}

// toolTextBtn 工具栏图标+文字按钮，幽灵样式。
func (a *app) toolTextBtn(icon *ui.SVG, label string, enabled func() bool, onClick func()) {
	ui.Row().Style(s.Direction(s.Horizontal), s.Height(28), s.Padding(0, 10, 0, 8), s.Gap(space3), s.NoShrink(true),
		s.Align(s.Center), s.Radius(radiusControl), s.TextColor(cText), s.FontSize(textBody),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)),
		s.Disabled(s.Opacity(0.4), s.Cursor(s.CursorDefault))).
		Focusable().Role(ui.RoleButton).Label(label).
		Disabled(func() bool { return !enabled() }).
		OnClick(func() {
			if enabled() {
				onClick()
			}
		}).
		Children(func() {
			ui.Icon(iconSized(icon, 15)).Style(s.FontSize(textTitle), s.TextColor(cMuted))
			ui.Text(label).Style(s.MaxLines(1), s.NoShrink(true))
		})
}

func (a *app) connWindowView() {
	installThemes()
	a.setVer.Get() // 密度变了重画行高
	// 「连接后关闭窗口」勾选存 settings，默认勾选。
	ui.Effect(func() {
		v := a.connCloseAfter.Get()
		if a.getSettings().CloseConnAfterConnect() != v {
			a.updateSettings(func(st *settings.Settings) { st.CloseConnWindow = &v })
		}
	})
	hasSel := func() bool {
		return a.selected.Get() != "" || a.connSelGroup.Get() != ""
	}
	ui.Column().Style(fill, s.Background(cZebra), s.Padding(space5), s.Gap(10)).Children(func() {
		// 工具栏一排：新建/文件夹/删除/展开收起/密钥 | 显示已删除/筛选/搜索
		ui.Row().Style(s.Gap(space1), s.Align(s.Center)).Children(func() {
			always := func() bool { return true }
			a.toolTextBtn(iconPlus, "新建连接", always, func() {
				a.openForm(nil, a.connSelGroup.Peek())
			})
			a.toolTextBtn(iconNewDir, "新建文件夹", always, func() { a.openFolderForm("") })
			a.iconBtn(iconClose, "删除选中", hasSel, a.deleteSelected)
			ui.Dynamic(func() {
				a.expandedVer.Get()
				// 有收起的文件夹就一键展开，全部展开就一键收起。
				expand := false
				for _, g := range a.cfg.GroupNames() {
					if v, ok := a.expandedGroups[g]; ok && !v {
						expand = true
					}
				}
				icon, tip := iconCollapseAll, "收起全部文件夹"
				if expand {
					icon, tip = iconExpandAll, "展开全部文件夹"
				}
				a.iconBtn(icon, tip, always, func() {
					for _, g := range a.cfg.GroupNames() {
						a.expandedGroups[g] = expand
					}
					a.expandedVer.Set(a.expandedVer.Peek() + 1)
				})
			})
			a.toolTextBtn(iconKey, "密钥管理", always, a.openKeyWindow)
			ui.Spacer()
			ui.Checkbox(a.connShowDeleted, "显示已删除").
				Style(muted, s.FontSize(textBody), s.Margin(0, space3, 0, 0), s.NoShrink(true))
			ui.SelectNamed(a.connGroupFilter, a.connGroupOptions, groupFilterLabel).Label("文件夹筛选").
				Style(inputStyle, s.Width(140), s.MinWidth(0), s.NoShrink(true))
			ui.Row().Style(searchRow,
				s.Width(320), s.MinWidth(220), s.Shrink(1), s.Margin(0, 0, 0, space3)).Children(func() {
				ui.Icon(iconSized(iconSearch, 14)).Style(s.FontSize(textEmphasis), muted)
				ui.TextInput(a.connSearch).Placeholder("搜索连接").Label("搜索连接").
					Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0),
						s.Height(26), s.Padding(0), s.BorderWidth(0),
						s.Background(s.Transparent),
						s.Focused(s.BorderColor(s.Transparent)))
			})
		})
		// 五列表格：白面板细边框，表头次要灰小字
		// 表格面板空白点击取消选中，行/文件夹点击是内层优先不冒泡。
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Background(cPanel),
			s.BorderWidth(1), s.BorderColor(cBorder), s.Radius(radiusPanel)).OnClick(a.deselectConn).Children(func() {
			// 一条连接都没有时藏表头，和密钥管理一致；只是过滤无结果时留着。
			ui.Show(func() bool { a.connsVer.Get(); return len(a.cfg.Connections) > 0 }, func() {
				// 内缩圆角表头；margin+padding 与行 padding 对齐，列不错位。
				ui.Row().Style(s.Height(22), s.Margin(space2, space2, 0, space2),
					s.Padding(0, 8, 0, 8), gutterRight(a.connScroll, 8), s.Gap(space4), s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
					head := s.Of(s.FontSize(textCaption), s.TextColor(cMuted))
					ui.Text("名称").Style(head, s.Grow(1), s.Basis(0), s.MinWidth(200), s.MaxWidth(520), s.Padding(0, 0, 0, 32))
					ui.Text("主机").Style(head, s.Width(190))
					ui.Text("端口").Style(head, s.Width(56), s.NoShrink(true))
					ui.Text("用户名").Style(head, s.Width(110))
					// Basis(32) 抵名称列左内缩 32，弹性份额与行等分、列对齐。
					ui.Text("备注").Style(head, s.Grow(1), s.Basis(32), s.MinWidth(120), s.MaxWidth(420))
				})
			})
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.connScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Column().Style(s.Gap(0), s.Padding(4, 0, 4, 0), gutterRight(a.connScroll, 0)).Children(func() {
					ui.Dynamic(a.connRows)
				})
			})
		})
		ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(func() {
			ui.Checkbox(a.connCloseAfter, "连接后关闭窗口").
				Style(s.FontSize(textBody), s.TextColor(cText))
			ui.Spacer()
			ui.Text(func() string {
				total, deleted := 0, 0
				a.connsVer.Get()
				for _, c := range a.cfg.Connections {
					if c.Deleted {
						deleted++
					} else {
						total++
					}
				}
				if deleted > 0 {
					return fmt.Sprintf("共 %d 条连接，%d 条已删除", total, deleted)
				}
				return fmt.Sprintf("共 %d 条连接", total)
			}).Style(muted, s.FontSize(textCaption))
		})
	})
	a.formDialog()
	a.alertsConn.mount()
	a.folderDialog()
	alertDialog(a.deleteOpen, "删除这个连接？",
		func() string {
			if c := a.cfg.Find(a.deleteID); c != nil {
				return "「" + c.Name + "」会移到已删除，勾「显示已删除」能恢复，密码保留。"
			}
			return ""
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: a.doSoftDelete})
	alertDialog(a.purgeOpen, "彻底删除这个连接？",
		func() string {
			if c := a.cfg.Find(a.purgeID); c != nil {
				return "「" + c.Name + "」和系统凭据库里保存的密码会一起删掉，找不回来。"
			}
			return ""
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "彻底删除", Destructive: true, OnClick: a.doPurge})
	alertDialog(a.folderDelOpen, "删除这个文件夹？",
		func() string {
			n := 0
			for _, c := range a.cfg.Connections {
				if c.Group == a.folderDelName {
					n++
				}
			}
			if n > 0 {
				return fmt.Sprintf("文件夹「%s」里有 %d 条连接，会移到未分组，连接本身不删。",
					a.folderDelName, n)
			}
			return "文件夹「" + a.folderDelName + "」是空的，删掉它。"
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: func() {
			snap := a.cfgSnapshot()
			a.cfg.DeleteGroup(a.folderDelName)
			if a.saveCfgOrRestore(snap) {
				a.connSelGroup.Set("")
			}
		}})
}

// groupFilterLabel 文件夹筛选下拉的显示名。
func groupFilterLabel(v string) string {
	switch {
	case v == "all":
		return "全部"
	case v == "none":
		return "未分组"
	default:
		return strings.TrimPrefix(v, "g:")
	}
}

// deleteSelected 工具栏 ✕：文件夹删文件夹，已删除连接彻底删，其余软删除。
func (a *app) deleteSelected() {
	if g := a.connSelGroup.Peek(); g != "" {
		a.folderDelName = g
		a.folderDelOpen.Set(true)
		return
	}
	c := a.selectedConn()
	if c == nil {
		return
	}
	if c.Deleted {
		a.purgeID = c.ID
		a.purgeOpen.Set(true)
		return
	}
	a.deleteID = c.ID
	a.deleteOpen.Set(true)
}

// connFilter 当前过滤条件。
func (a *app) connFilter() store.Filter {
	f := store.Filter{Query: a.connSearch.Get(), ShowDeleted: a.connShowDeleted.Get()}
	switch v := a.connGroupFilter.Get(); {
	case v == "none":
		f.GroupSet = true
	case strings.HasPrefix(v, "g:"):
		f.GroupSet, f.Group = true, strings.TrimPrefix(v, "g:")
	}
	return f
}

// connRows 表格行：文件夹行可展开收起，连接行双击连接，右键菜单按状态给。
func (a *app) connRows() {
	a.expandedVer.Get()
	a.connsVer.Get() // 配置变化靠它触发重画，数据读 cfg
	rows := a.cfg.Rows(a.connFilter(), a.expandedGroups)
	if len(rows) == 0 {
		if strings.TrimSpace(a.connSearch.Peek()) != "" {
			emptyState(iconSearch, "没有匹配的连接", "", func() {
				ui.Button("清除搜索").Style(btn).OnClick(func() { a.connSearch.Set("") })
			})
		} else {
			emptyState(iconServer, "还没有连接", "", func() {
				ui.PrimaryButton("＋ 新建连接").Style(btnPrimary).
					OnClick(func() { a.openForm(nil, a.connSelGroup.Peek()) })
			})
		}
		return
	}
	for i, row := range rows {
		if row.Folder {
			a.folderRow(row)
		} else {
			a.connRow(row.Conn, i%2 == 1)
		}
	}
}

func (a *app) folderRow(row store.Row) {
	g := row.Group
	expanded := true
	if v, ok := a.expandedGroups[g]; ok {
		expanded = v
	}
	chev := iconChevD
	if !expanded {
		chev = iconChevR
	}
	toggle := func() {
		a.expandedGroups[g] = !expanded
		a.expandedVer.Set(a.expandedVer.Peek() + 1)
	}
	ui.Row().Style(s.Dynamic(func() s.Attr {
		base := s.Of(s.Direction(s.Horizontal), s.Height(a.rowH()), s.Padding(0, space5),
			s.Gap(space4), s.Align(s.Center), s.Cursor(s.CursorPointer),
			s.BorderWidth(1), s.BorderColor(s.Transparent),
			s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
		if a.connSelGroup.Get() == g {
			return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
		}
		return base
	})).Focusable().Role(ui.RoleButton).Label(g).Checked(a.connSelGroup.Get() == g).Expanded(expanded).
		OnClick(func() {
			now := time.Now()
			double := a.lastClickID == "g:"+g && now.Sub(a.lastClickAt) < 400*time.Millisecond
			a.lastClickID, a.lastClickAt = "g:"+g, now
			a.selected.Set("")
			a.connSelGroup.Set(g)
			if double {
				toggle()
			}
		}).
		ContextMenu(func(m *ui.Menu) {
			menuStyle(m)
			m.Item("新建连接").Icon(miPlus).OnClick(func() { a.openForm(nil, g) })
			m.Item("重命名").Icon(miEdit).OnClick(func() { a.openFolderForm(g) })
			m.Separator()
			m.Item("删除文件夹").Icon(miTrash).Danger().OnClick(func() {
				a.folderDelName = g
				a.folderDelOpen.Set(true)
			})
		}).
		Children(func() {
			ui.Row().Style(s.Width(24), s.Height(22), s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer)).Focusable().TabStop(false).Role(ui.RoleButton).Label("展开收起 " + g).Expanded(expanded).
				OnClick(toggle).
				Children(func() {
					ui.Icon(iconSized(chev, 12)).Style(s.FontSize(textCaption), s.TextColor(cMuted))
				})
			ui.Icon(iconSized(iconFolder, 15)).Style(s.FontSize(textTitle), s.TextColor(cFolder))
			ui.Text(g).Style(s.FontSize(textBody),
				s.TextColor(cText), s.MaxLines(1)).TooltipTruncated().Description(g)
			ui.Text(strconv.Itoa(row.Count)).Style(muted, s.FontSize(textCaption))
			ui.Spacer()
		})
}

// connRowLabel 连接行无障碍标签：已连接状态拼进标签，纯函数可测。
func connRowLabel(name string, connected bool) string {
	if connected {
		return name + "，已连接"
	}
	return name
}

// connConnected 该连接现在有没有活标签。渲染/Label 函数里调用会
// 订阅 tabs 与各标签 exited，连接/断开时标签与绿点随状态更新，
// 不停留在建行时的快照。
func (a *app) connConnected(connID string) bool {
	for _, t := range a.tabs.Get() {
		if t.connID == connID && !t.exited.Get() {
			return true
		}
	}
	return false
}

func (a *app) connRow(c store.Connection, alt bool) {
	name := c.Name
	textColor, mutedColor := cText, cMuted
	if c.Deleted {
		name += "（已删除）"
		textColor, mutedColor = cMuted, cMuted
	}
	ui.Row().Style(s.Dynamic(func() s.Attr {
		base := s.Of(s.Direction(s.Horizontal), s.Height(a.rowH()), s.Padding(0, space5),
			s.Gap(space4), s.Align(s.Center), s.Cursor(s.CursorPointer),
			s.BorderWidth(1), s.BorderColor(s.Transparent),
			s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
		_ = alt
		if a.selected.Get() == c.ID {
			return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
		}
		return base
	})).Focusable().Role(ui.RoleButton).Label(func() string { return connRowLabel(name, a.connConnected(c.ID)) }).Checked(a.selected.Get() == c.ID).
		OnClick(func() { a.clickConn(c) }).
		ContextMenu(func(m *ui.Menu) { a.connMenu(m, c) }).
		Children(func() {
			// 名称列容器与表头同约束，缩进和图标都在列内，后面列不错位。
			ui.Row().Style(s.Grow(1), s.Basis(0), s.MinWidth(200), s.MaxWidth(520), s.Gap(space4), s.Align(s.Center)).Children(func() {
				// 文件夹里的连接缩进一层，和文件夹行拉开层级；未分组不缩进。
				if c.Group != "" {
					ui.Box().Style(s.Width(28), s.MinWidth(0), s.NoShrink(true))
				}
				ui.Row().Style(s.Width(24), s.Align(s.Center), s.Justify(s.End),
					s.Gap(space3)).Children(func() {
					// 已连接的绿点，只在连着时出现
					ui.Box().Label(func() string {
						if a.connConnected(c.ID) {
							return "已连接"
						}
						return ""
					}).Tooltip(func() string {
						if a.connConnected(c.ID) {
							return "已连接"
						}
						return ""
					}).Style(s.Width(7), s.Height(7), s.Radius(4),
						s.Dynamic(func() s.Attr {
							if a.connConnected(c.ID) {
								return s.Background(cGreen)
							}
							return s.Background(s.Transparent)
						}))
					ui.Icon(iconSized(iconServer, 15)).Style(s.FontSize(textTitle), s.TextColor(mutedColor))
				})
				ui.Text(name).Style(s.FontSize(textBody),
					s.TextColor(textColor), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).TooltipTruncated().Description(name)
			})
			ui.Text(c.Host).Style(mono, s.FontSize(textCaption), s.TextColor(mutedColor),
				s.Width(190), s.MaxLines(1)).TooltipTruncated().Description(c.Host)
			ui.Text(strconv.Itoa(c.Port)).Style(mono, s.FontSize(textCaption),
				s.TextColor(mutedColor), s.Width(56), s.NoShrink(true), s.MaxLines(1))
			ui.Text(c.User).Style(s.FontSize(textBody), s.TextColor(mutedColor),
				s.Width(110), s.MaxLines(1)).TooltipTruncated().Description(c.User)
			ui.Text(c.Note).Style(s.FontSize(textBody), s.TextColor(mutedColor),
				s.Grow(1), s.Basis(0), s.MinWidth(120), s.MaxWidth(420), s.MaxLines(1))
		})
}

// connMenu 连接右键菜单：正常 / 已删除两套。
func (a *app) connMenu(m *ui.Menu, c store.Connection) {
	menuStyle(m)
	if c.Deleted {
		m.Item("恢复").Icon(miRestore).OnClick(func() { a.restoreConn(c) })
		m.Separator()
		m.Item("彻底删除").Icon(miTrash).Danger().OnClick(func() {
			a.purgeID = c.ID
			a.purgeOpen.Set(true)
		})
		return
	}
	m.Item("连接").Icon(miConnect).OnClick(func() { a.connect(c) })
	m.Item("编辑").Icon(miEdit).OnClick(func() { a.openForm(&c, "") })
	m.Item("复制一份").Icon(miCopy).OnClick(func() { a.duplicateConn(c) })
	m.Submenu("移动到", func(sub *ui.Menu) {
		menuStyle(sub)
		sub.Item("未分组").Icon(miFolder).Checked(c.Group == "").
			OnClick(func() { a.moveConn(c, "") })
		for _, g := range a.cfg.GroupNames() {
			g := g
			sub.Item(g).Icon(miFolder).Checked(c.Group == g).
				OnClick(func() { a.moveConn(c, g) })
		}
	})
	m.Separator()
	m.Item("删除").Icon(miTrash).Danger().OnClick(func() {
		a.deleteID = c.ID
		a.deleteOpen.Set(true)
	})
}

// openFolderForm 新建（old 为空）或重命名文件夹。
func (a *app) openFolderForm(old string) {
	a.folderEditOld = old
	a.fFolderName.Set(old)
	a.folderFormOpen.Set(true)
}

func (a *app) folderDialog() {
	ui.Dialog(a.folderFormOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgS))
		title := "新建文件夹"
		if a.folderEditOld != "" {
			title = "重命名文件夹"
		}
		a.dlgHeader(title, "", func() { a.folderFormOpen.Set(false) })
		dlgField("文件夹名", func() {
			in := ui.TextInput(a.fFolderName).Placeholder("VPS").OnSubmit(a.saveFolderForm)
			if a.folderEditOld != "" {
				in.SetTextSelection(0, len([]rune(a.fFolderName.Peek())))
			}
			in.Label("文件夹名").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0)).AutoFocus()
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).OnClick(func() { a.folderFormOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.saveFolderForm)
		})
	})
}

func (a *app) saveFolderForm() {
	snap := a.cfgSnapshot()
	name := strings.TrimSpace(a.fFolderName.Peek())
	var err error
	if a.folderEditOld == "" {
		err = a.cfg.AddGroup(name)
	} else {
		err = a.cfg.RenameGroup(a.folderEditOld, name)
	}
	if err != nil {
		a.restoreCfg(snap)
		a.alertsConn.error("文件夹没保存", err.Error()+"，改好再保存。")
		return
	}
	if a.saveCfgOrRestore(snap) {
		if a.folderEditOld != "" && a.folderEditOld != name {
			// 展开态与分组过滤跟着新名走，不留旧名残留。
			if v, ok := a.expandedGroups[a.folderEditOld]; ok && a.expandedGroups != nil {
				a.expandedGroups[name] = v
				delete(a.expandedGroups, a.folderEditOld)
				a.expandedVer.Set(a.expandedVer.Peek() + 1)
			}
			if a.connGroupFilter.Peek() == "g:"+a.folderEditOld {
				a.connGroupFilter.Set("g:" + name)
			}
			if a.connSelGroup.Peek() == a.folderEditOld {
				a.connSelGroup.Set(name)
			}
		}
		a.folderFormOpen.Set(false)
	}
}

// syncRecent 把设置里的最近记录同步到界面信号。
func (a *app) syncRecent() {
	st := a.getSettings()
	a.recent.Set(st.RecentConnections)
	a.recentOff.Set(st.RecentCleared)
}

// clearRecent 清空最近记录，清完保持空，不提供撤销。
// 没最近记录也执行：从未连过时列表列的是全部连接，清空同样要能清掉。
func (a *app) clearRecent() {
	a.updateSettings(func(st *settings.Settings) { st.ClearRecent() })
	a.syncRecent()
}

// deselectConn 点列表空白取消连接/文件夹选中。
func (a *app) deselectConn() {
	a.selected.Set("")
	a.connSelGroup.Set("")
}

// quickEmptyButtons 快速连接空状态双按钮：新建连接在上、连接管理在下。
func (a *app) quickEmptyButtons() {
	ui.Column().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
		ui.PrimaryButton("＋ 新建连接").Style(btnPrimary, s.Width(160), s.Height(32), s.FontSize(textEmphasis)).
			OnClick(func() { a.openConnWindow(); a.openForm(nil, "") })
		ui.Button("连接管理").Style(btn, s.Width(160), s.Height(32), s.FontSize(textEmphasis)).
			OnClick(a.openConnWindow)
	})
}

// connPicker 没开标签时的「快速连接」列表：最近连接优先，双击直连；
// 从未连过列全部，清空后保持空，已删除的不出现。
func (a *app) connPicker() {
	// 白底铺满右区，与连接后终端贴边一致，连接前后边缘不跳。
	ui.Column().Style(fill, s.Background(cPanel)).Children(func() {
		// 空白点击取消选中，行/连接/清空按钮是内层优先不冒泡。
		ui.Column().Style(fill).OnClick(a.deselectConn).Children(func() {
			// 内容限宽 700 居中：宽窗时名称列不被拉空。
			ui.Row().Style(fill, s.Justify(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MaxWidth(700), s.Height(s.Fill), s.Padding(60, 0, 0, 0)).Children(func() {
					ui.Row().Style(s.Height(40), s.Padding(0, space6), s.Gap(space4), s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
						ui.Text("快速连接").Style(s.FontSize(textEmphasis),
							s.TextColor(cText), s.Grow(1))
						// 列表非空时标题行右侧留低调入口：没连接左上按钮藏了，
						// 空状态有大按钮，这里只补列表态，保证随时能进管理器。
						ui.Show(func() bool { return len(a.quickConns()) > 0 }, func() {
							ui.Button("连接管理").Style(btnGhost, s.Background(s.Transparent), s.Height(24), s.FontSize(textCaption)).OnClick(a.openConnWindow)
						})
						// 清空常驻标题行：直接清、不弹窗不撤销，只是最近记录，连接本身不动。
						ui.Button("清空").Style(btnGhost, s.Background(s.Transparent), s.Height(24), s.FontSize(textCaption)).OnClick(a.clearRecent)
						// 设置齿轮在清空后面：没连接命令栏藏了，设置入口留标题行；
						// 标题行空状态也常驻，空列表同样能进设置。
						a.iconBtn(iconGear, "设置", func() bool { return true }, a.openSettings)
					})
					ui.Dynamic(func() {
						// 一条连接都没有：中间放大按钮引导首次新建；有连接只列列表。
						has := false
						a.connsVer.Get()
						for _, c := range a.cfg.Connections {
							if !c.Deleted {
								has = true
								break
							}
						}
						if !has {
							emptyState(iconServer, "还没有连接", "", a.quickEmptyButtons)
							return
						}
						// 列表为空（如清空最近记录）时一并隐藏表头，直接居中展示空状态。
						list := a.quickConns()
						if len(list) == 0 {
							title := "还没有连接"
							if a.recentOff.Get() {
								title = "最近连接已清空"
							}
							emptyState(iconServer, title, "", a.quickEmptyButtons)
							return
						}
						// 内缩圆角表头，消除方角外露。
						// margin 4 + padding 12 = 行 padding 16，列与行逐像素对齐。
						ui.Row().Style(s.Height(22), s.Margin(space2, space2, 0, space2),
							s.Padding(0, 12, 0, 12), gutterRight(a.quickScroll, 12), s.Gap(space4),
							s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
							head := s.Of(s.FontSize(textCaption), s.TextColor(cMuted))
							ui.Row().Style(s.Width(30), s.NoShrink(true))
							ui.Text("名称").Style(head, s.Grow(1), s.MinWidth(140))
							ui.Text("文件夹").Style(head, s.Width(200), s.NoShrink(true))
							ui.Text("用户名").Style(head, s.Width(110), s.NoShrink(true))
							ui.Row().Style(s.Width(64), s.NoShrink(true))
						})
						ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.quickScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
							ui.Column().Style(s.Gap(0), s.Padding(space1, 0, space3, 0), gutterRight(a.quickScroll, 0)).Children(func() {
								a.quickList(list)
							})
						})
					})
				})
			})
		})
	})
}

// quickConns 返回快速连接页当前要展示的连接列表（最近记录优先，过滤已删）。
func (a *app) quickConns() []store.Connection {
	byID := map[string]store.Connection{}
	valid := map[string]bool{}
	var all []store.Connection
	a.connsVer.Get()
	for _, c := range a.cfg.Connections {
		if c.Deleted {
			continue
		}
		byID[c.ID] = c
		valid[c.ID] = true
		all = append(all, c)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Group != all[j].Group {
			return all[i].Group < all[j].Group
		}
		return all[i].Name < all[j].Name
	})
	allIDs := make([]string, len(all))
	for i, c := range all {
		allIDs[i] = c.ID
	}
	var list []store.Connection
	for _, id := range settings.QuickIDs(a.recent.Get(), a.recentOff.Get(), valid, allIDs) {
		list = append(list, byID[id])
	}
	return list
}

// quickList 快速连接的行：最近记录优先（过滤已删/软删除连接）；
// 从未连过列全部方便首连，点过清空就真的空。
func (a *app) quickList(list []store.Connection) {
	for _, c := range list {
		c := c
		path := "/"
		if c.Group != "" {
			path = "/" + c.Group
		}
		ui.Row().Style(s.Dynamic(func() s.Attr {
			base := s.Of(s.Direction(s.Horizontal), s.Height(36), s.Padding(0, space6),
				s.Gap(space4), s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider),
				s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
			if a.selected.Get() == c.ID {
				return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
			}
			return base
		})).Focusable().Role(ui.RoleButton).Label(func() string { return connRowLabel(c.Name, a.connConnected(c.ID)) }).Checked(a.selected.Get() == c.ID).
			OnClick(func() { a.clickConn(c) }).
			ContextMenu(func(m *ui.Menu) {
				menuStyle(m)
				m.Item("连接").Icon(miConnect).OnClick(func() { a.connect(c) })
				m.Item("编辑").Icon(miEdit).OnClick(func() {
					a.openConnWindow()
					a.openForm(&c, "")
				})
				m.Item("复制一份").Icon(miCopy).OnClick(func() { a.duplicateConn(c) })
				m.Separator()
				m.Item("删除").Icon(miTrash).Danger().OnClick(func() {
					a.openConnWindow()
					a.deleteID = c.ID
					a.deleteOpen.Set(true)
				})
			}).
			Children(func() {
				ui.Row().Style(s.Width(30), s.Height(30), s.Align(s.Center), s.Justify(s.Center),
					s.Radius(radiusControl), s.NoShrink(true),
					s.BorderWidth(1), s.BorderColor(cBorder),
					s.Dynamic(func() s.Attr {
						if a.selected.Get() == c.ID {
							return s.Background(cSelection)
						}
						return s.Background(cNoticeBg)
					})).Children(func() {
					ui.Icon(iconSized(iconServer, 16)).Style(s.FontSize(16),
						s.Dynamic(func() s.Attr {
							if a.selected.Get() == c.ID {
								return s.TextColor(cAccent)
							}
							return s.TextColor(cMuted)
						}))
				})
				ui.Text(c.Name).Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(140), s.MaxLines(1)).TooltipTruncated().Description(c.Name)
				ui.Text(path).Style(muted, s.FontSize(textBody), s.Width(200), s.NoShrink(true), s.MaxLines(1)).TooltipTruncated().Description(path)
				ui.Text(c.User).Style(muted, mono, s.FontSize(textCaption), s.Width(110), s.NoShrink(true), s.MaxLines(1)).TooltipTruncated().Description(c.User)
				ui.Row().Style(s.Width(64), s.Justify(s.End), s.NoShrink(true)).Children(func() {
					ui.Button("连接").Style(btn, s.Height(26), s.Padding(0, space4), s.FontSize(textCaption)).
						OnClick(func() { a.connect(c) })
				})
			})
	}
}
