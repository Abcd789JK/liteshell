// 设置与窗口状态：存 exe 同目录 settings.json，改完即时生效。
package app

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/termscheme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

var monitorIntervals = []int{0, 1, 2, 3, 5}

func (a *app) getSettings() settings.Settings {
	a.setMu.Lock()
	defer a.setMu.Unlock()
	return a.settings
}

// settingsSaveDelay 设置落盘防抖：拖列宽/分隔条这类高频改动合并成一次写。
const settingsSaveDelay = 400 * time.Millisecond

// updateSettings 改设置、即时生效，落盘防抖合并。settings.json 是坏的
// 就不覆盖，改动只在本机这次运行生效（设置窗口里有说明）。
func (a *app) updateSettings(fn func(*settings.Settings)) {
	a.setMu.Lock()
	prev := a.settings
	fn(&a.settings)
	a.settings.Sanitize()
	cur := a.settings
	if reflect.DeepEqual(prev, cur) {
		a.setMu.Unlock()
		return
	}
	if !a.settingsBroken {
		a.setDirty = true
		if a.setSaveTimer != nil {
			a.setSaveTimer.Stop()
		}
		a.setSaveTimer = time.AfterFunc(settingsSaveDelay, a.flushSettings)
	}
	a.setMu.Unlock()
	a.setVer.Set(a.setVer.Peek() + 1)
	a.applySettingsDiff(prev, cur)
}

// flushSettings 立即落盘待存设置（防抖到时、关窗、存窗口状态时调用）。
func (a *app) flushSettings() {
	a.setMu.Lock()
	if a.setSaveTimer != nil {
		a.setSaveTimer.Stop()
		a.setSaveTimer = nil
	}
	if !a.setDirty || a.settingsBroken {
		a.setDirty = false
		a.setMu.Unlock()
		return
	}
	a.setDirty = false
	cur := a.settings
	if a.changedOnDisk(a.settingsPath, a.setStamp) {
		a.setDirty = true
		a.setMu.Unlock()
		a.alertsSet.error("设置已被其他实例修改", "为防互相覆盖本次没落盘。关掉多余的 LiteShell 窗口后重启再改。")
		return
	}
	err := cur.Save(a.settingsPath)
	if err == nil {
		a.setStamp = stampOf(a.settingsPath)
	} else {
		a.setDirty = true
	}
	a.setMu.Unlock()
	if err != nil {
		a.alertsSet.errorRaw("保存设置失败", errHuman, err.Error())
	}
}

// applySettings 启动时全量应用。
func (a *app) applySettings(cur settings.Settings) {
	a.applySettingsDiff(settings.Settings{Theme: "\x00"}, cur)
	a.showFiles()
}

// applySettingsDiff 只应用变了的域：改列宽不再遍历标签/重建主题/刷文件表。
func (a *app) applySettingsDiff(prev, cur settings.Settings) {
	if prev.Theme != cur.Theme {
		switch cur.Theme {
		case settings.ThemeLight:
			mygo.Theme.SetSource(mygo.ThemeLight)
		case settings.ThemeDark:
			mygo.Theme.SetSource(mygo.ThemeDark)
		default:
			mygo.Theme.SetSource(mygo.ThemeSystem)
		}
		a.refreshWindowBG()
	}
	fontChanged := prev.TerminalFontFamily != cur.TerminalFontFamily ||
		prev.TerminalFontSize != cur.TerminalFontSize
	if fontChanged || prev.CopyOnSelect != cur.CopyOnSelect ||
		prev.RightClickPaste != cur.RightClickPaste {
		for _, t := range a.tabs.Peek() {
			if t.term != nil {
				if fontChanged {
					t.term.SetFont(a.termFont())
				}
				t.term.SetCopyOnSelect(copyOnSelect(cur))
				t.term.SetRightClick(rightClick(cur))
			}
		}
	}
	if prev.Theme != cur.Theme || prev.TerminalScheme != cur.TerminalScheme ||
		prev.SchemeFollowAppearance != cur.SchemeFollowAppearance {
		a.applyScheme(cur)
	}
	if prev.FollowCd != cur.FollowCd {
		// 只在设置值真变时同步：文件面板勾选改的是信号，
		// 无关设置变化不能把勾选打回旧设置值。
		a.followCd.Set(cur.FollowCd)
	}
	if prev.ShowHiddenFiles != cur.ShowHiddenFiles {
		a.showFiles() // 显示隐藏文件开关立刻反映到文件表
	}
}

// effectiveScheme 当前实际用的配色：跟随外观时浅色外观换浅色配色。
func (a *app) effectiveScheme(cur settings.Settings) string {
	dark := cur.Theme == settings.ThemeDark ||
		(cur.Theme == settings.ThemeSystem && cur.SchemeFollowAppearance && mygo.Theme.IsDark())
	return termscheme.Effective(cur.TerminalScheme, cur.SchemeFollowAppearance, dark)
}

// applyScheme 配色即时作用于已开标签。
func (a *app) applyScheme(cur settings.Settings) {
	th := schemeTheme(a.effectiveScheme(cur))
	for _, t := range a.tabs.Peek() {
		if t.term != nil {
			t.term.SetTheme(th, th)
		}
	}
}

func copyOnSelect(cur settings.Settings) terminal.CopyOnSelect {
	if cur.CopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func rightClick(cur settings.Settings) terminal.RightClickAction {
	if cur.RightClickPaste {
		return terminal.RightClickPaste
	}
	return terminal.RightClickContextMenu
}

// termFont 新终端和改字号/字体共用。
func (a *app) termFont() terminal.Font {
	cur := a.getSettings()
	return terminal.Font{Family: cur.TerminalFontFamily, Size: float32(cur.TerminalFontSize)}
}

// termOptions 新终端共用选项：光标样式与回溯行数框架只在建终端时收，
// 改了对新开的标签生效；字体/选中复制/右键粘贴有 setter，老标签也跟。
func (a *app) termOptions() terminal.Options {
	cur := a.getSettings()
	cursor := terminal.CursorBlock
	switch cur.CursorStyle {
	case "bar":
		cursor = terminal.CursorBar
	case "underline":
		cursor = terminal.CursorUnderline
	}
	return terminal.Options{
		// 左右内边距 8（框架默认 6）：右侧给细滚动条留 gutter，
		// 拖动时滑块变宽也不压末列；列数框架按可用宽重算。
		Padding:      terminal.Padding{X: 8, Y: 4},
		Font:         a.termFont(),
		Theme:        schemeTheme(a.effectiveScheme(cur)),
		DarkTheme:    schemeTheme(a.effectiveScheme(cur)),
		Cursor:       cursor,
		Scrollback:   cur.ScrollbackLines * 256, // 框架按字节收，约每行 256 字节
		CopyOnSelect: copyOnSelect(cur),
		RightClick:   rightClick(cur),
	}
}

// rowH 表格行高固定标准档 28，不做密度选项。
func (a *app) rowH() float32 { return 22 }

var setPages = []string{"外观", "终端", "连接", "监控", "文件", "命令", "关于"}

// setPageIcons 与 setPages 一一对应，选中页图标上苹果蓝。
var setPageIcons = []*ui.SVG{iconPalette, iconTerminal, iconServer, iconActivity, iconFolder, iconCommand, iconInfo}

// openSettings 打开独立设置窗口，控件信号先和当前设置对齐。
func (a *app) openSettings() {
	if a.setWin != nil && !a.setWin.IsDestroyed() {
		a.setWin.Focus()
		return
	}
	a.syncSettingSignals()
	win := mygo.NewWindow(mygo.WindowOptions{
		BackgroundColor: windowBG,
		Title:           "设置", Width: 660, Height: 660,
		MinWidth: 640, MinHeight: 440,
		Content: ui.View(a.settingsWindowView),
	})
	setWindowIcon(win)
	a.setWin = win
	win.OnClosed(func() {
		flushAllTextSettings()
		a.flushSettings()
		if a.alertsSet != nil {
			a.alertsSet.cancelAll()
			a.alertsSet.reset() // 次级窗关了不永久关死弹窗中心，重开还能弹
		}
		if a.setWin == win {
			a.setWin = nil
		}
	})
}

func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return 0
}

func (a *app) syncSettingSignals() {
	cur := a.getSettings()
	a.setTheme.Set(indexOf([]string{settings.ThemeSystem, settings.ThemeLight, settings.ThemeDark}, cur.Theme))
	a.setFont.Set(cur.TerminalFontSize)
	a.setFontFamily.Set(cur.TerminalFontFamily)
	a.setCursor.Set(indexOf([]string{"block", "bar", "underline"}, cur.CursorStyle))
	a.setScrollback.Set(cur.ScrollbackLines)
	a.setCopyOnSelect.Set(cur.CopyOnSelect)
	a.setRightPaste.Set(cur.RightClickPaste)
	a.setTimeout.Set(cur.ConnectTimeoutSec)
	a.setKeepalive.Set(cur.KeepaliveSec)
	a.setAutoRecon.Set(cur.AutoReconnect)
	a.connCloseAfter.Set(cur.CloseConnAfterConnect())
	interval := 2
	for i, v := range monitorIntervals {
		if v == cur.MonitorIntervalSec {
			interval = i
		}
	}
	a.setInterval.Set(interval)
	a.setProcRows.Set(cur.MonitorProcRows)
	a.setHistPoints.Set(cur.HistoryPoints)
	a.setFollow.Set(cur.FollowCd)
	a.setShowHidden.Set(cur.ShowHiddenFiles)
	a.setDownloadDir.Set(cur.DownloadDir)
	a.setTransferNote.Set(cur.TransferNotify)
	a.setConfirmWindow.Set(cur.ConfirmCloseWindow)
	a.setConfirmSession.Set(cur.ConfirmCloseSession)
	a.setSchemeFollow.Set(cur.SchemeFollowAppearance)
	a.setAutoSelect.Set(cur.AutoSelectTab)
	a.setDanger.Set(cur.DangerConfirm)
	a.setScheme.Set(cur.TerminalScheme)
	opts := []string{}
	for _, sc := range termscheme.All() {
		opts = append(opts, sc.ID)
	}
	a.setSchemeOpts.Set(opts)
	a.setConcurrency.Set(cur.TransferConcurrency)
}

// bind 控件信号一变就写设置；与当前值相同不重复落盘（打开对齐时触发）。
func bind[T comparable](sig *ui.Signal[T], get func() T, set func(T)) {
	ui.Effect(func() {
		if v := sig.Get(); v != get() {
			set(v)
		}
	})
}

// 文本设置防抖落盘：逐键输入不每次写盘，停 500ms 或失焦/回车才存。
var textSaveGen = map[string]int{}
var textSavePending = map[string]func(){}

func bindTextDebounced(key string, sig *ui.Signal[string], get func() string, set func(string)) {
	ui.Effect(func() {
		v := sig.Get()
		if v == get() {
			return
		}
		textSaveGen[key]++
		gen := textSaveGen[key]
		textSavePending[key] = func() { set(v) }
		time.AfterFunc(500*time.Millisecond, func() {
			mygo.RunOnMain(func() {
				if textSaveGen[key] == gen {
					flushTextSetting(key)
				}
			})
		})
	})
}

// flushAllTextSettings 立即落盘全部文本设置待存值（关设置窗/关窗时，
// 防抖还没到就退出不丢最后输入）。
func flushAllTextSettings() {
	keys := make([]string, 0, len(textSavePending))
	for k := range textSavePending {
		keys = append(keys, k)
	}
	for _, k := range keys {
		flushTextSetting(k)
	}
}

// flushTextSetting 立即落盘某文本设置的待存值。
func flushTextSetting(key string) {
	if fn := textSavePending[key]; fn != nil {
		delete(textSavePending, key)
		textSaveGen[key]++
		fn()
	}
}

func (a *app) settingsWindowView() {
	installThemes()
	cur := func() settings.Settings { return a.getSettings() }
	bind(a.setTheme, func() int {
		return indexOf([]string{settings.ThemeSystem, settings.ThemeLight, settings.ThemeDark}, cur().Theme)
	}, func(i int) {
		a.updateSettings(func(st *settings.Settings) {
			st.Theme = []string{settings.ThemeSystem, settings.ThemeLight, settings.ThemeDark}[i]
		})
	})
	bindTextDebounced("fontFamily", a.setFontFamily, func() string { return cur().TerminalFontFamily },
		func(v string) {
			a.updateSettings(func(st *settings.Settings) { st.TerminalFontFamily = strings.TrimSpace(v) })
		})
	bind(a.setCursor, func() int {
		return indexOf([]string{"block", "bar", "underline"}, cur().CursorStyle)
	}, func(i int) {
		a.updateSettings(func(st *settings.Settings) {
			st.CursorStyle = []string{"block", "bar", "underline"}[i]
		})
	})
	bind(a.setScrollback, func() int { return cur().ScrollbackLines },
		func(v int) { a.updateSettings(func(st *settings.Settings) { st.ScrollbackLines = v }) })
	bind(a.setCopyOnSelect, func() bool { return cur().CopyOnSelect },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.CopyOnSelect = v }) })
	bind(a.setRightPaste, func() bool { return cur().RightClickPaste },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.RightClickPaste = v }) })
	bind(a.setTimeout, func() int { return cur().ConnectTimeoutSec },
		func(v int) { a.updateSettings(func(st *settings.Settings) { st.ConnectTimeoutSec = v }) })
	bind(a.setKeepalive, func() int { return cur().KeepaliveSec },
		func(v int) { a.updateSettings(func(st *settings.Settings) { st.KeepaliveSec = v }) })
	bind(a.setAutoRecon, func() bool { return cur().AutoReconnect },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.AutoReconnect = v }) })
	bind(a.connCloseAfter, func() bool { return cur().CloseConnAfterConnect() },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.CloseConnWindow = &v }) })
	bind(a.setInterval, func() int {
		for i, v := range monitorIntervals {
			if v == cur().MonitorIntervalSec {
				return i
			}
		}
		return 2
	}, func(i int) {
		a.updateSettings(func(st *settings.Settings) { st.MonitorIntervalSec = monitorIntervals[i] })
		a.wakeMonitor() // 关闭改回开启时唤醒等待中的监控循环
	})
	bind(a.setProcRows, func() int { return cur().MonitorProcRows },
		func(v int) { a.updateSettings(func(st *settings.Settings) { st.MonitorProcRows = v }) })
	bind(a.setHistPoints, func() int { return cur().HistoryPoints },
		func(v int) { a.updateSettings(func(st *settings.Settings) { st.HistoryPoints = v }) })
	bind(a.setFollow, func() bool { return cur().FollowCd },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.FollowCd = v }) })
	bind(a.setShowHidden, func() bool { return cur().ShowHiddenFiles },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.ShowHiddenFiles = v }) })
	bindTextDebounced("downloadDir", a.setDownloadDir, func() string { return cur().DownloadDir },
		func(v string) {
			a.updateSettings(func(st *settings.Settings) { st.DownloadDir = strings.TrimSpace(v) })
		})
	bind(a.setTransferNote, func() bool { return cur().TransferNotify },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.TransferNotify = v }) })
	bind(a.setConfirmWindow, func() bool { return cur().ConfirmCloseWindow },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.ConfirmCloseWindow = v }) })
	bind(a.setConfirmSession, func() bool { return cur().ConfirmCloseSession },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.ConfirmCloseSession = v }) })
	bind(a.setSchemeFollow, func() bool { return cur().SchemeFollowAppearance },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.SchemeFollowAppearance = v }) })
	bind(a.setAutoSelect, func() bool { return cur().AutoSelectTab },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.AutoSelectTab = v }) })
	bind(a.setDanger, func() bool { return cur().DangerConfirm },
		func(v bool) { a.updateSettings(func(st *settings.Settings) { st.DangerConfirm = v }) })
	bind(a.setScheme, func() string { return cur().TerminalScheme },
		func(v string) { a.updateSettings(func(st *settings.Settings) { st.TerminalScheme = v }) })
	bind(a.setConcurrency, func() int { return cur().TransferConcurrency },
		func(v int) { a.updateSettings(func(st *settings.Settings) { st.TransferConcurrency = v }) })

	ui.Row().Style(fill, s.Background(cPanel)).Children(func() {
		// 左导航
		ui.Column().Style(s.Width(156), s.Height(s.Fill), s.Padding(space5, space4), s.Gap(space1),
			s.Background(cMaterial), s.BorderWidth(0, 1, 0, 0), s.BorderColor(cBorder)).Children(func() {
			for i, name := range setPages {
				i, name := i, name
				ui.Row().Style(s.Dynamic(func() s.Attr {
					base := s.Of(s.Direction(s.Horizontal), s.Height(26), s.Padding(0, 12, 0, 10), s.Gap(space4),
						s.Align(s.Center), s.Radius(radiusSmall), s.Cursor(s.CursorPointer),
						s.FontSize(textBody), s.TextColor(cText), s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)),
						s.BorderWidth(1), s.BorderColor(s.Transparent))
					if a.setPage.Get() == i {
						return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)), s.TextColor(cAccent))
					}
					return base
				})).Focusable().Role(ui.RoleButton).Label(name).
					OnClick(func() { a.setPage.Set(i) }).
					Children(func() {
						ui.Box().Style(s.Width(2), s.Height(16), s.Radius(1), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								if a.setPage.Get() == i {
									return s.Background(cAccent)
								}
								return s.Background(s.Transparent)
							}))
						ui.Icon(iconSized(setPageIcons[i], 15)).Style(s.FontSize(textTitle), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								if a.setPage.Get() == i {
									return s.TextColor(cAccent)
								}
								return s.TextColor(cMuted)
							}))
						ui.Text(name).Style(s.MaxLines(1), s.NoShrink(true))
					})
			}
		})
		// 右内容页
		ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.setScroll).Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Padding(16), gutterRight(a.setScroll, 16), s.Gap(space4)).Children(func() {
				if a.settingsBroken {
					ui.Text("settings.json 是坏的，这里的改动只对这次运行生效，不会覆盖它。先修好或删掉它再改。").
						Style(s.FontSize(textCaption), s.TextColor(cRed))
				}
				ui.DynamicOn(a.setPage.Get, func(page int) {
					switch page {
					case 0:
						a.setPageAppearance()
					case 1:
						a.setPageTerminal()
					case 2:
						a.setPageConnection()
					case 3:
						a.setPageMonitor()
					case 4:
						a.setPageFiles()
					case 5:
						a.setPageCommands()
					default:
						a.setPageAbout()
					}
				})
			})
		})
	})
	a.alertsSet.mount()
	a.updateDialog()
	a.licenseDialog()
}

// setRow 一行设置：标签在控件上方左对齐小字，和连接表单同规格；
// hint 是控件下的一句说明（可空），只留控件本身说不清的。
func setRow(label, hint string, build func()) {
	ui.Column().Style(s.Gap(space2)).Children(func() {
		ui.Text(label).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
		if build != nil {
			ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(build)
		}
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(textCaption), s.TextColor(cMuted))
		}
	})
}

// setSwitch 开关行：开关旁的文字就是标签，不再在上面重复一遍。
func setSwitch(label, hint string, sig *ui.Signal[bool]) {
	ui.Column().Style(s.Gap(space2)).Children(func() {
		ui.Switch(sig, label)
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(textCaption), s.TextColor(cMuted))
		}
	})
}

// setDivider 设置页分组发丝线：一页里的几组设置靠它分开，不加组标题。
func setDivider() {
	ui.Box().Style(s.Height(1), s.Background(cDivider))
}

func (a *app) setPageAppearance() {
	ui.Text("外观").Style(dlgTitle)
	setRow("主题", "", func() {
		segmented(a.setTheme, "主题", "跟随系统", "浅色", "深色")
	})
	setRow("默认布局", "", func() {
		ui.Button("恢复默认布局").Style(btn).OnClick(a.restoreDefaultLayout)
	})
}

// currentWinSize 当前主窗口大小；窗口还没建（测试）时用保存的状态。
func (a *app) currentWinSize() (int, int) {
	if a.win != nil && !a.win.IsDestroyed() && !a.win.IsMinimized() {
		if b := a.win.Bounds(); b.Width > 0 && b.Height > 0 {
			return b.Width, b.Height
		}
	}
	w := a.getSettings().Window
	return w.Width, w.Height
}

// defaultLayout 当前窗口大小对应的三栏默认尺寸。
func (a *app) defaultLayout() (leftW, bottomH, treeW float32) {
	w, h := a.currentWinSize()
	return settings.DefaultLayout(w, h)
}

// refreshSplitResets 窗口大小变了，双击分隔条的恢复值跟着重算；
// 已拖定的分隔条位置不动，差额由终端吸收。
func (a *app) refreshSplitResets() {
	left, bottom, tree := a.defaultLayout()
	if a.leftSplit != nil {
		a.leftSplit.Reset(left)
	}
	if a.bottomSplit != nil {
		a.bottomSplit.Reset(bottom)
	}
	if a.treeSplit != nil {
		a.treeSplit.Reset(tree)
	}
}

// restoreDefaultLayout 三栏一起回到默认比例，立即生效并保存，窗口大小不变。
func (a *app) restoreDefaultLayout() {
	left, bottom, tree := a.defaultLayout()
	a.leftW.Set(left)
	if a.bottomHidden.Peek() {
		a.bottomHPrev = bottom // 收起中只记展开高度，不把底栏撑开
	} else {
		a.sftpH.Set(bottom)
	}
	a.treeW.Set(tree)
	a.updateSettings(func(s *settings.Settings) {
		s.Window.LeftW, s.Window.BottomH, s.Window.TreeW = left, bottom, tree
	})
}

func (a *app) setPageTerminal() {
	ui.Text("终端").Style(dlgTitle)
	setRow("字号", "", func() {
		ui.Button("−").Style(btn, s.Width(26), s.Padding(0)).Label("减小字号").OnClick(func() { a.stepFont(-1) })
		ui.Text(func() string { return fmt.Sprintf("%.0f", a.setFont.Get()) }).
			Style(mono, s.FontSize(textBody), s.TextColor(cText), s.Width(28), s.TextAlign(s.Center))
		ui.Button("＋").Style(btn, s.Width(26), s.Padding(0)).Label("增大字号").OnClick(func() { a.stepFont(1) })
	})
	setRow("字体", "", func() {
		ui.TextInput(a.setFontFamily).Placeholder("系统等宽字体").
			OnSubmit(func() { flushTextSetting("fontFamily") }).
			Label("终端字体").OnFocusLeave(func() { flushTextSetting("fontFamily") }).
			Style(inputStyle, s.Width(240))
	})
	setRow("光标样式", "", func() {
		segmented(a.setCursor, "光标样式", "方块", "竖线", "下划线")
	})
	setRow("滚动回溯", "光标和回溯对新开的标签生效。", func() {
		a.stepper("滚动回溯", a.setScrollback, 500, 50000, 500, "行")
	})
	setDivider()
	setSwitch("选中自动复制", "", a.setCopyOnSelect)
	setSwitch("右键粘贴", "关掉时右键出菜单。", a.setRightPaste)
	setDivider()
	setRow("配色方案", "", func() {
		ui.SelectNamed(a.setScheme, a.setSchemeOpts, func(id string) string {
			return termscheme.Lookup(id).Name
		}).Label("配色方案").Style(inputStyle, s.Width(240), s.MinWidth(0))
	})
	// 配色预览紧跟配色方案：底色块 + 示例字 + 16 色点，静态条不带阴影。
	ui.DynamicOn(a.setScheme.Get, func(id string) {
		sc := termscheme.Lookup(id)
		ui.Row().Style(s.Padding(12, 16), s.Gap(space5),
			s.Align(s.Center), s.Radius(radiusControl), s.Background(s.Hex(sc.Background)),
			s.BorderWidth(1), s.BorderColor(cBorder)).Children(func() {
			ui.Text("root@server-1:~# ls").Style(mono, s.FontSize(textBody),
				s.TextColor(s.Hex(sc.Foreground)), s.NoShrink(true))
			ui.Row().Style(s.Gap(4), s.Wrap(true)).Children(func() {
				for _, hex := range sc.Palette {
					ui.Row().Style(s.Width(14), s.Height(14), s.Radius(4),
						s.Background(s.Hex(hex)))
				}
			})
		})
	})
	setSwitch("配色跟随外观", "", a.setSchemeFollow)
	setDivider()
	ui.Text("F6 轮换焦点，Shift+F6 反向。").
		Style(s.FontSize(textCaption), s.TextColor(cMuted))
}

func (a *app) setPageConnection() {
	ui.Text("连接").Style(dlgTitle)
	setRow("连接超时", "", func() {
		a.stepper("连接超时", a.setTimeout, 3, 120, 1, "秒")
	})
	setRow("保活间隔", "0 为关。", func() {
		a.stepper("保活间隔", a.setKeepalive, 0, 600, 5, "秒")
	})
	setDivider()
	setSwitch("断线自动重连", "断开后等 3 秒重连，最多 5 次。", a.setAutoRecon)
	setSwitch("连接后关闭连接管理", "", a.connCloseAfter)
	setSwitch("自动选中新标签", "", a.setAutoSelect)
}

func (a *app) setPageMonitor() {
	ui.Text("监控").Style(dlgTitle)
	setRow("刷新间隔", "磁盘固定 30 秒一轮。", func() {
		segmented(a.setInterval, "刷新间隔", "关闭", "1 秒", "2 秒", "3 秒", "5 秒")
	})
	setRow("进程表行数", "", func() {
		a.stepper("进程表行数", a.setProcRows, 3, 15, 1, "行")
	})
	setRow("历史图点数", "", func() {
		a.stepper("历史图点数", a.setHistPoints, 30, 240, 10, "点")
	})
}

func (a *app) setPageFiles() {
	ui.Text("文件").Style(dlgTitle)
	setSwitch("跟随终端 cd", "每个标签工具栏上也能单独开关。", a.setFollow)
	setSwitch("显示隐藏文件", "", a.setShowHidden)
	setDivider()
	setRow("下载默认目录", "默认桌面 LiteShell 文件夹，留空每次选。", func() {
		ui.TextInput(a.setDownloadDir).Placeholder("每次弹窗选").
			OnSubmit(func() { flushTextSetting("downloadDir") }).
			Label("下载默认目录").OnFocusLeave(func() { flushTextSetting("downloadDir") }).
			Style(inputStyle, s.Width(260))
		ui.Button("浏览").Style(btn).OnClick(func() {
			go func() {
				paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent: a.setWin, Title: "选下载默认目录", Directory: true,
				})
				if err == nil && len(paths) > 0 {
					mygo.RunOnMain(func() { a.setDownloadDir.Set(paths[0]) })
				}
			}()
		})
	})
	setDivider()
	setSwitch("传输完成提示", "", a.setTransferNote)
	setRow("并行传输数", "", func() {
		a.stepper("并行传输数", a.setConcurrency, 1, 8, 1, "个")
	})
}

func (a *app) setPageCommands() {
	ui.Text("命令").Style(dlgTitle)
	setSwitch("危险命令确认", "只拦名字带 ⚠️ 的快捷命令，命令框手输不拦。", a.setDanger)
	setSwitch("关闭窗口确认", "", a.setConfirmWindow)
	setSwitch("关闭标签确认", "", a.setConfirmSession)
}

func (a *app) setPageAbout() {
	ui.Text("关于").Style(dlgTitle)
	setRow("版本", "", func() {
		ui.Text("LiteShell "+mygo.App.Version()).
			Style(s.FontSize(textBody), s.TextColor(cText))
	})
	setRow("在线升级", "下载校验后手动替换，不自动重启。", func() {
		ui.Button("检查更新").Style(btn).OnClick(a.checkUpdate)
	})
	setRow("配置目录", filepath.Dir(a.settingsPath), func() {
		ui.Button("打开配置目录").Style(btn).OnClick(func() {
			if err := mygo.Shell.OpenPath(filepath.Dir(a.settingsPath)); err != nil {
				a.alertsSet.errorRaw("打开失败", errHuman, err.Error())
			}
		})
	})
	setRow("开源许可", "LiteShell 与第三方组件的许可全文。", func() {
		ui.Button("查看许可").Style(btn).OnClick(a.openLicenses)
	})
}

// openLicenses 打开内嵌许可全文；编辑器状态懒建，之后复用。
func (a *app) openLicenses() {
	if a.licenseEditor == nil {
		buf := editor.NewBuffer(a.licenseText)
		buf.SetLanguage(editor.LanguageFor("licenses.md"))
		a.licenseEditor = &editor.State{
			Buffer: buf, ReadOnly: true, SoftWrap: true,
			LineNumbers: editor.LineNumbersOff, NoFolding: true, NoActiveLine: true,
			KeepScrollbars: true, Font: editor.Font{Size: textBody}, LineHeight: 1.5,
			Theme: vscodeEditorTheme(), RenderFindBar: vscodeFindBar,
			NoStickyScroll: true, Label: "开源许可全文",
		}
	}
	a.licenseEditor.SetScrollY(0)
	a.licenseOpen.Set(true)
}

// licenseDialog 许可全文弹窗，挂在设置窗口；只读可选中复制、Ctrl+F 查找。
func (a *app) licenseDialog() {
	ui.Dialog(a.licenseOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(620), s.MaxWidth(s.Percent(94)),
			s.Height(560), s.MaxHeight(s.Percent(96)))
		ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(func() {
			ui.Text("开源许可").Style(dlgTitle, s.Grow(1))
			copyBtn(a.licenseText)
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Background(cPanel),
			s.Radius(radiusPanel), s.BorderWidth(1), s.BorderColor(cBorder)).Children(func() {
			if a.licenseEditor != nil {
				editor.View(a.licenseEditor).Style(s.Grow(1), s.Width(s.Fill), s.Padding(space2, 0)).Focus()
			}
		})
		dlgFooter(func() {
			ui.Button("关闭").Style(dlgBtn).AutoFocus().
				OnClick(func() { a.licenseOpen.Set(false) })
		})
	})
}

// parseStepper 解析步进器输入并钳制到范围。
func parseStepper(text string, lo, hi int) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, false
	}
	return min(max(v, lo), hi), true
}

// stepper 数字步进：− 输入框 ＋ 单位，可直接输入，Shift+点击步长 ×10。
func (a *app) stepper(name string, sig *ui.Signal[int], lo, hi, step int, unit string) {
	text := ui.NewSignal(strconv.Itoa(sig.Peek()))
	editing := false
	ui.Effect(func() {
		if v := sig.Get(); !editing {
			text.Set(strconv.Itoa(v))
		}
	})
	commit := func() {
		if v, ok := parseStepper(text.Peek(), lo, hi); ok {
			sig.Set(v)
		}
		text.Set(strconv.Itoa(sig.Peek()))
	}
	stepBy := func(dir int) {
		n := step
		if ui.Current().Modifiers()&ui.Shift != 0 {
			n *= 10
		}
		sig.Set(min(max(sig.Peek()+dir*n, lo), hi))
	}
	ui.Button("−").Style(btn, s.Width(26), s.Padding(0)).Label("减小" + name).OnClick(func() { stepBy(-1) })
	ui.TextInput(text).OnSubmit(commit).
		Label(name).Tooltip("可直接输入，Shift+点击步长 ×10").
		OnFocus(func(in bool) {
			editing = in
			if !in {
				commit()
			}
		}).
		Style(inputStyle, mono, s.Width(64), s.TextAlign(s.Center))
	ui.Button("＋").Style(btn, s.Width(26), s.Padding(0)).Label("增大" + name).OnClick(func() { stepBy(1) })
	ui.Text(unit).Style(s.FontSize(textBody), s.TextColor(cMuted))
}

func (a *app) stepFont(delta float64) {
	size := a.setFont.Peek() + delta
	if size < 10 {
		size = 10
	}
	if size > 24 {
		size = 24
	}
	a.setFont.Set(size)
	a.updateSettings(func(s *settings.Settings) { s.TerminalFontSize = size })
}

// saveWindowState 关闭时保存窗口大小、位置、最大化和分隔条位置。
func (a *app) saveWindowState() {
	if a.win == nil {
		return
	}
	maximized := a.win.IsMaximized()
	bounds := a.lastNormal
	if !maximized && !a.win.IsMinimized() {
		bounds = a.win.Bounds()
	}
	leftW, bottomH, treeW := a.leftW.Peek(), a.sftpH.Peek(), a.treeW.Peek()
	if a.bottomHidden.Peek() && a.bottomHPrev >= 120 {
		bottomH = a.bottomHPrev // 收起态别把页签条高存成展开高度
	}
	a.updateSettings(func(s *settings.Settings) {
		s.Window.Maximized = maximized
		if bounds.Width > 0 && bounds.Height > 0 {
			s.Window.X, s.Window.Y = bounds.X, bounds.Y
			s.Window.HasPos = true
			s.Window.Width, s.Window.Height = bounds.Width, bounds.Height
		}
		s.Window.LeftW, s.Window.BottomH, s.Window.TreeW = leftW, bottomH, treeW
	})
	a.flushSettings() // 关窗路径不等防抖
}

// trackWindow 记录非最大化时的窗口 bounds，最大化关闭后恢复的是这个大小；
// 大小一变双击分隔条的恢复值也跟着重算（最大化时按最大化尺寸算）。
func (a *app) trackWindow() {
	note := func() {
		if a.win.IsMinimized() {
			return // 最小化期间尺寸是过渡值，不重算布局、不改分区
		}
		a.refreshSplitResets()
		a.clampLayout()
		if a.win.IsMaximized() {
			return
		}
		if b := a.win.Bounds(); b.Width > 0 && b.Height > 0 {
			a.lastNormal = b
		}
	}
	a.win.OnResize(note)
	a.win.OnMove(note)
}

// windowOptions 按保存的状态建主窗口：大小先钳进工作区（小屏幕上
// 默认 1680×1020 不超出），位置露得不够就居中。
func windowOptions(state settings.WindowState) mygo.WindowOptions {
	var areas []settings.Rect
	primary := 0
	for i, d := range mygo.Screen.Displays() {
		areas = append(areas, settings.Rect{
			X: d.WorkArea.X, Y: d.WorkArea.Y,
			Width: d.WorkArea.Width, Height: d.WorkArea.Height,
		})
		if d.Primary {
			primary = i
		}
	}
	state = settings.FitToWorkArea(state, areas, primary)
	opts := mygo.WindowOptions{
		BackgroundColor: windowBG,
		Title:           "LiteShell " + mygo.App.Version(),
		Width:           state.Width, Height: state.Height,
		MinWidth: 900, MinHeight: 560,
	}
	if state.HasPos {
		r := settings.Rect{X: state.X, Y: state.Y, Width: state.Width, Height: state.Height}
		if settings.VisibleEnough(r, areas) {
			opts.Position = &mygo.Point{X: state.X, Y: state.Y}
		}
	}
	return opts
}

// refreshWindowBG 主题切换后刷全部已开窗口背景，二级窗口标题栏跟着变色。
func (a *app) refreshWindowBG() {
	for _, w := range []*mygo.Window{a.win, a.connWin, a.keyWin, a.setWin} {
		if w != nil && !w.IsDestroyed() {
			_ = w.SetBackgroundColor(windowBG)
		}
	}
	for _, ed := range a.editors {
		if ed.win != nil && !ed.win.IsDestroyed() {
			_ = ed.win.SetBackgroundColor(windowBG)
		}
	}
}
