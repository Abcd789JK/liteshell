// 底部面板：命令输入框 + 文件/传输/命令/服务四页签，布局参考 FinalShell。
package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Abcd789JK/liteshell/internal/commands"
	"github.com/Abcd789JK/liteshell/internal/dirtree"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/monitor"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	bottomFiles = iota
	bottomTransfers
	bottomCommands
	bottomServices
)

// bottomBarH 底栏收起后只剩页签条的高度：上下边距 2 + 页签 27 + 底边框 1。
const bottomBarH = 32

// toggleBottom 收起/展开底部面板：收起只留页签条，终端吃满；
// 状态存 settings，重启保持。传输在后台队列里跑，隐藏不中断。
func (a *app) toggleBottom() {
	if a.bottomHidden.Peek() {
		a.bottomHidden.Set(false)
		h := a.bottomHPrev
		if h < 120 {
			_, h, _ = a.defaultLayout()
		}
		a.sftpH.Set(h)
	} else {
		a.bottomHPrev = a.sftpH.Peek()
		a.bottomHidden.Set(true)
		a.sftpH.Set(bottomBarH)
	}
	hidden := a.bottomHidden.Peek()
	a.updateSettings(func(s *settings.Settings) { s.BottomHidden = hidden })
}

// bottomPane 页签条在上、内容区在下。命令框在终端列底部。
// 收起时只剩页签条 32，终端吃满、无空白带。
func (a *app) bottomPane() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(cPanel)).Children(func() {
		ui.Row().Style(s.Padding(2, 10), s.Align(s.Center), s.NoShrink(true),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(cBorder)).Children(func() {
			// 页签无外层胶囊：选中灰片、其余无底，图标保留。
			ui.Row().Style(s.Direction(s.Horizontal), s.Gap(space1), s.NoShrink(true)).Children(func() {
				a.bottomTabBtn(bottomFiles, iconFolder, "文件", true)
				a.bottomTabBtn(bottomTransfers, iconTransfer, "传输", false)
				a.bottomTabBtn(bottomCommands, iconCommand, "命令", false)
				a.bottomTabBtn(bottomServices, iconActivity, "服务", false)
			})
			ui.Spacer()
			ui.Dynamic(func() {
				icon, label := iconChevD, "收起底栏"
				if a.bottomHidden.Get() {
					icon, label = iconChevU, "展开底栏"
				}
				a.iconBtn(icon, label, func() bool { return true }, a.toggleBottom)
			})
		})
		ui.Show(func() bool { return !a.bottomHidden.Get() }, func() {
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.DynamicOn(a.bottomTab.Get, func(tab int) {
					switch tab {
					case bottomTransfers:
						a.transfersPane()
					case bottomServices:
						a.servicesPane()
					case bottomCommands:
						a.commandsPane()
					default:
						a.filesPane()
					}
				})
			})
		})
	})
}

func (a *app) bottomTabBtn(tab int, icon *ui.SVG, label string, first bool) {
	row := ui.Row()
	if first {
		row.Ref(&a.bottomTabEl)
	}
	row.Style(s.Dynamic(func() s.Attr {
		if a.bottomTab.Get() == tab {
			return bottomTabOn
		}
		return bottomTabItem
	})).Focusable().Role(ui.RoleButton).Label(label).
		OnClick(func() {
			a.bottomTab.Set(tab)
			if tab == bottomTransfers {
				a.refreshTransfers() // 不在传输页期间只更角标，进页补刷列表
			}
			if a.bottomHidden.Peek() {
				a.toggleBottom()
			}
		}).
		Children(func() {
			// 选中页签图标上苹果蓝，非选中灰。
			ui.Icon(iconSized(icon, 14)).Style(s.FontSize(textEmphasis), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					if a.bottomTab.Get() == tab {
						return s.TextColor(cAccent)
					}
					return s.TextColor(cMuted)
				}))
			ui.Text(label).Style(s.MaxLines(1), s.NoShrink(true))
			// 传输页签角标：只计传输中+排队+失败，结束的消失。
			if tab == bottomTransfers {
				ui.Show(func() bool { return a.transferBadge != nil && a.transferBadge.Get() > 0 }, func() {
					ui.Text(func() string { return fmt.Sprint(a.transferBadge.Get()) }).
						Style(s.FontSize(textCaption), s.TextColor(cWhite), s.Background(cAccentBtn),
							s.Padding(0, 6), s.Radius(9), s.NoShrink(true), s.MaxLines(1))
				})
			}
		})
}

// filesPane 文件页签：地址框通栏在上（横跨目录树），下方左侧目录树 +
// 右侧文件列表，分隔可拖。拖放上传挂在整页上。
func (a *app) filesPane() {
	pane := ui.Column().Style(fill, s.Dynamic(func() s.Attr {
		if a.dropOver.Get() && a.fileReady.Get() {
			return s.Of(s.Background(cSelection),
				s.BorderWidth(2), s.BorderColor(cAccent), s.Radius(radiusControl))
		}
		return s.Background(cPanel)
	}))
	// 从资源管理器拖文件/文件夹进来上传到当前目录。
	pane.OnFileDragOver(func(over bool) { a.dropOver.Set(over) })
	pane.OnFileDrop(func(paths []string) {
		a.dropOver.Set(false)
		t := a.active()
		if t == nil || t.filesClient() == nil || len(paths) == 0 {
			return
		}
		dir, snap := t.fileDir, t.snapshot() // 意图产生时捕获代数，确认弹窗后不变
		go func() {
			defer recoverPanic("上传")
			a.uploadPaths(t, snap, dir, paths)
		}()
	})
	pane.Children(func() {
		// 无可用 SFTP 会话（连接中/已断开）只出居中空状态，不摆空架子；
		// 地址框等状态都在信号里，空状态期间不动，连上原样恢复。
		ui.DynamicOn(a.fileReady.Get, func(ready bool) {
			if !ready {
				a.fileEmptyState()
				return
			}
			ui.Show(func() bool { return a.dropOver.Get() && a.fileReady.Get() }, func() {
				ui.Text(func() string { return "松开上传到 " + a.filePath.Get() }).
					Style(s.Padding(space4, space5, 0), s.FontSize(textBody),
						s.TextColor(cAccent), s.TextAlign(s.Center))
			})
			a.fileToolbar()
			_, _, tree := a.defaultLayout()
			a.treeSplit = ui.Split(a.treeW, a.treePane, a.sftpPane).Reset(tree).
				LimitsFunc(func(room float32) ui.SplitLimits { return ui.SplitLimits{FirstMin: 110, FirstMax: 420, SecondMin: 504} })
			a.treeSplit.Style(s.Grow(1), s.Width(s.Fill))
		})
	})
}

// fileEmptyState 文件页无可用 SFTP 时的空状态：按 fileMsg 分
// 未连接/已断开/加载中/错误四态，文案与入口齐，不一律「未连接」。
func (a *app) fileEmptyState() {
	ui.Dynamic(func() {
		msg := a.fileMsg.Get()
		if msg == "" {
			msg = "未连接"
		}
		t := a.active()
		if t != nil { // 订阅断开/重连状态，按钮可用性跟着变
			if t.exited != nil {
				t.exited.Get()
			}
			if t.reconnecting != nil {
				t.reconnecting.Get()
			}
		}
		switch {
		case strings.Contains(msg, "加载中") || strings.Contains(msg, "连接 SFTP") ||
			strings.Contains(msg, "重新连接"):
			emptyState(iconFolderOpen, msg, "", func() { spinner("加载中") })
		case msg == "已断开":
			var action func()
			if a.canReconnect(t) {
				action = func() {
					ui.Button("重新连接").Style(btn).OnClick(func() { a.reconnectTab(t) })
				}
			}
			emptyState(iconFolderOpen, "已断开", "", action)
		case msg == "未连接":
			// 入口在快速连接/工具栏，这里不重复放连接管理按钮。
			emptyState(iconFolderOpen, "未连接", "", nil)
		default: // SFTP/目录错误：原文案 + 重试入口
			emptyState(iconFolderOpen, msg, "", func() {
				ui.Button("重试").Style(btn).OnClick(func() {
					if t := a.active(); t != nil {
						a.loadDir(t, "")
					}
				})
			})
		}
	})
}

// treePane 目录树：从 / 懒加载，点箭头展开、点名字跳转，当前目录高亮。
// 虚拟列表只建视口行（数千子目录不全量建元素）；整棵树一个 Tab 停靠，
// 方向键移动游标、左右展开收起、回车跳转，行内箭头不进 Tab 序。
func (a *app) treePane() {
	if a.treeCursor == nil {
		a.treeCursor = ui.NewSignal("")
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(cBorder)).
		Focusable().Label("目录树").OnKey(a.treeKey).Children(func() {
		// key 订阅 treeVer：syncTree 建树、重连置 nil 都靠它通知重算；
		// key 值只随标签与树有无变化，展开/加载 bump 不重建列表。
		ui.DynamicOn(func() string {
			a.treeVer.Get()
			t := a.active()
			if t == nil {
				return ""
			}
			if t.exited != nil {
				t.exited.Get() // 断开/重连状态变化也要重算文案
			}
			switch {
			case t.tree != nil && t.snapshot().sess != nil:
				return "tab:" + t.id
			case t.exited != nil && t.exited.Peek():
				return "disc"
			case t.snapshot().sess == nil:
				return ""
			default: // 已连接、树还没建（syncTree 马上建）
				return "load"
			}
		}, func(id string) {
			t := a.active()
			if t == nil || !strings.HasPrefix(id, "tab:") {
				msg := "未连接"
				switch id {
				case "disc":
					msg = "已断开"
				case "load":
					msg = "加载中…"
				}
				ui.Text(msg).Style(muted, s.FontSize(textCaption), s.Padding(space2, space4))
				return
			}
			lst := ui.List(func() []dirtree.Row {
				a.treeVer.Get() // 展开/加载完成时刷新行集，列表内部 diff 不重建
				if t.tree == nil {
					return nil
				}
				return t.tree.Rows()
			}, func(r dirtree.Row) string { return r.Path },
				func(r dirtree.Row, _ ui.ListRow) { a.treeRowView(t, r) })
			a.treeList = lst
			lst.RowHeight(treeRowH).RowStyle(s.Of(s.Radius(radiusSmall), s.Padding(0, 2)))
			lst.RowLabel(func(r dirtree.Row) string { return r.Path })
			lst.ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.treeScroll)
			lst.Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill), s.Padding(space1, 0, 0, 0),
				gutterRight(a.treeScroll, 2))
			// 切标签/重连后树重建、导航换目录：把当前目录行滚入视口。
			// AfterFrame 每帧都跑，只在当前目录变化时滚一次；
			// 每帧都 ScrollTo 会把滚轮滚走的位置立刻拉回来（滑不动）。
			lastCur := ""
			ui.AfterFrame(func() {
				if a.treeList != lst || t.tree == nil {
					return
				}
				cur := dirtree.VisibleAncestor(a.getSettings().ShowHiddenFiles, t.fileDir)
				if a.treeSel != "" {
					cur = a.treeSel
				}
				if cur == lastCur {
					return
				}
				lastCur = cur
				for i, r := range t.tree.Rows() {
					if r.Path == cur {
						lst.ScrollTo(i, 0)
						break
					}
				}
			})
		})
	})
}

// treeRowView 树的一行：缩进 + 箭头 + 文件夹名，当前目录高亮，
// 键盘游标停在别行时给浅底区分。点箭头只展开/收起、不改选中态，
// 悬停底色也只出在名字区。行本身不进 Tab 序。
func (a *app) treeRowView(t *tab, r dirtree.Row) {
	arrow := iconChevR
	if r.Expanded {
		arrow = iconChevD
	}
	row := ui.Row().Style(s.Dynamic(func() s.Attr {
		a.treeVer.Get() // 右键选中变化靠 treeVer 通知
		current := dirtree.VisibleAncestor(a.getSettings().ShowHiddenFiles, a.filePath.Get())
		if a.treeSel != "" {
			current = a.treeSel
		}
		switch {
		case current == r.Path:
			return s.Of(treeRowOn, s.Height(treeRowH), s.Width(s.Fill),
				s.Hover(s.Background(cSelection)), s.Pressed(s.Background(cSelection)))
		case a.treeCursor.Get() == r.Path:
			return s.Of(treeRow, s.Height(treeRowH), s.Width(s.Fill), s.Background(cHover),
				s.Hover(s.Background(cHover)), s.Pressed(s.Background(cHover)))
		default:
			return s.Of(treeRow, s.Height(treeRowH), s.Width(s.Fill),
				s.Hover(s.Background(s.Transparent)), s.Pressed(s.Background(s.Transparent)))
		}
	}))
	row.ContextMenu(func(m *ui.Menu) { a.treeMenu(m, t, r.Path) })
	row.Children(func() {
		ui.Row().Style(s.Width(float32(r.Depth * 14)))
		ui.Row().Style(s.Width(24), s.Height(treeRowH), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
			Focusable().TabStop(false).Role(ui.RoleButton).Label("展开/收起 " + r.Path).Expanded(r.Expanded).
			OnKey(func(k ui.KeyEvent) bool {
				if k.Mods == 0 && k.Key == ui.KeyEnter {
					a.treeCursor.Set(r.Path) // 键盘操作保留游标，鼠标点箭头不选中
					a.toggleTree(t, r.Path)
					return true // 不冒泡到容器误当回车跳转
				}
				return false
			}).
			OnClick(func() { a.toggleTree(t, r.Path) }).
			Children(func() {
				ui.Icon(iconSized(arrow, 12)).Style(s.FontSize(textCaption), s.TextColor(cMuted))
			})
		ui.Row().Style(s.Dynamic(func() s.Attr {
			a.treeVer.Get()
			current := dirtree.VisibleAncestor(a.getSettings().ShowHiddenFiles, a.filePath.Get())
			if a.treeSel != "" {
				current = a.treeSel
			}
			base := s.Of(s.Direction(s.Horizontal), s.Gap(space3), s.Align(s.Center),
				s.Grow(1), s.MinWidth(0), s.Height(treeRowH), s.Radius(radiusSmall),
				s.Cursor(s.CursorPointer))
			if current == r.Path {
				return s.Of(base, s.Hover(s.Background(cSelectionHover)),
					s.Pressed(s.Background(cSelectionHover)))
			}
			return s.Of(base, s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
		})).
			TabStop(false).Label(r.Path).
			OnClick(func() {
				a.treeSel = ""
				a.treeCursor.Set(r.Path)
				a.loadDir(t, r.Path)
			}).
			Children(func() {
				ui.Icon(iconSized(iconFolder, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cFolder))
				ui.Text(r.Name).Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).TooltipTruncated().Description(r.Path)
			})
	})
}

// treeAct 方向键对游标行的动作。
type treeAct int

const (
	treeActNone treeAct = iota
	treeActToggle
	treeActOpen
)

// treeKeyMove 纯逻辑：给定可见行与游标算按键后的游标与动作，
// handled 为假表示这键不归目录树管（放行给上层）。
func treeKeyMove(rows []dirtree.Row, cur string, key ui.Key) (next string, act treeAct, handled bool) {
	if len(rows) == 0 {
		return cur, treeActNone, false
	}
	idx := -1
	for i, r := range rows {
		if r.Path == cur {
			idx = i
			break
		}
	}
	if idx < 0 { // 游标不在可见行：上下键落到首/末行，其余不管
		switch key {
		case ui.KeyDown, ui.KeyHome, ui.KeyPageDown:
			return rows[0].Path, treeActNone, true
		case ui.KeyUp, ui.KeyEnd, ui.KeyPageUp:
			return rows[len(rows)-1].Path, treeActNone, true
		}
		return cur, treeActNone, false
	}
	r := rows[idx]
	clamp := func(i int) string {
		return rows[min(max(i, 0), len(rows)-1)].Path
	}
	switch key {
	case ui.KeyUp:
		return clamp(idx - 1), treeActNone, true
	case ui.KeyDown:
		return clamp(idx + 1), treeActNone, true
	case ui.KeyHome:
		return rows[0].Path, treeActNone, true
	case ui.KeyEnd:
		return rows[len(rows)-1].Path, treeActNone, true
	case ui.KeyPageUp:
		return clamp(idx - 10), treeActNone, true
	case ui.KeyPageDown:
		return clamp(idx + 10), treeActNone, true
	case ui.KeyRight:
		if !r.Expanded {
			return cur, treeActToggle, true
		}
		if idx+1 < len(rows) && rows[idx+1].Depth > r.Depth {
			return rows[idx+1].Path, treeActNone, true
		}
		return cur, treeActNone, true
	case ui.KeyLeft:
		if r.Expanded {
			return cur, treeActToggle, true
		}
		for i := idx - 1; i >= 0; i-- {
			if rows[i].Depth < r.Depth {
				return rows[i].Path, treeActNone, true
			}
		}
		return cur, treeActNone, true
	case ui.KeyEnter:
		return cur, treeActOpen, true
	}
	return cur, treeActNone, false
}

// treeKey 目录树容器键盘：上下/Home/End/Page 移动，左右展开收起
// （收起态左键回父级），回车跳转。游标滚入视口。
func (a *app) treeKey(k ui.KeyEvent) bool {
	if k.Mods != 0 {
		return false
	}
	t := a.active()
	if t == nil || t.tree == nil {
		return false
	}
	rows := t.tree.Rows()
	cur := a.treeCursor.Peek()
	if cur == "" {
		cur = dirtree.VisibleAncestor(a.getSettings().ShowHiddenFiles, t.fileDir)
		if a.treeSel != "" {
			cur = a.treeSel
		}
	}
	next, act, handled := treeKeyMove(rows, cur, k.Key)
	if !handled {
		return false
	}
	a.treeCursor.Set(next)
	if a.treeList != nil {
		for i, r := range rows {
			if r.Path == next {
				a.treeList.ScrollTo(i, 0)
				break
			}
		}
	}
	switch act {
	case treeActToggle:
		a.toggleTree(t, next)
	case treeActOpen:
		a.treeSel = ""
		a.loadDir(t, next)
	}
	return true
}

// toggleTree 展开/收起树节点，未加载的层后台列目录。
func (a *app) toggleTree(t *tab, p string) {
	if t.tree == nil {
		return
	}
	need := t.tree.Toggle(p)
	a.treeVer.Set(a.treeVer.Peek() + 1)
	if need {
		a.loadTreeChildren(t, p)
	}
}

// syncTree 让目录树跟上当前目录：展开祖先链，未加载的层后台补。
// 主线程调用（loadDir 完成、切标签时）。
func (a *app) syncTree(t *tab) {
	if t == nil || t.snapshot().sess == nil || t.fileDir == "" {
		return
	}
	showHidden := a.getSettings().ShowHiddenFiles
	if !showHidden && a.treeSel != "" && dirtree.VisibleAncestor(false, a.treeSel) != a.treeSel {
		a.treeSel = "" // 隐藏目录已不进树，右键选中态别留着压住当前目录高亮
	}
	if t.tree == nil {
		t.tree = dirtree.New(showHidden)
	} else {
		t.tree.SetShowHidden(showHidden)
	}
	for _, p := range t.tree.EnsureAncestors(t.fileDir) {
		a.loadTreeChildren(t, p)
	}
	if a.active() == t {
		a.treeVer.Set(a.treeVer.Peek() + 1)
	}
}

// treeLoadingKey 在飞键带会话代数：旧代数加载在飞不挡新代数同目录加载。
func treeLoadingKey(t *tab, gen int64, dir string) string {
	return fmt.Sprintf("%s %d %s", t.id, gen, dir)
}

// loadTreeChildren 后台列一层子目录填进树，失败提示不崩。主线程调用。
func (a *app) loadTreeChildren(t *tab, dir string) {
	snap := t.snapshot()
	// 缓存里有就直接填，不发请求（和文件表共用同一份结果）。
	if fc := t.filesClientFor(snap); fc != nil && t.tree != nil {
		if entries, ok := fc.Cached(dir); ok {
			var names []string
			for _, e := range entries {
				if e.IsDir {
					names = append(names, e.Name)
				}
			}
			t.tree.SetChildren(dir, names)
			if a.active() == t {
				a.treeVer.Set(a.treeVer.Peek() + 1)
			}
			return
		}
	}
	key := treeLoadingKey(t, snap.gen, dir)
	if a.treeLoading[key] {
		return
	}
	if a.treeLoading == nil {
		a.treeLoading = map[string]bool{}
	}
	a.treeLoading[key] = true
	go func() {
		defer recoverPanic("目录树")
		// panic 也删在飞键，不让这一层永远加载不了。
		defer panicCleanup(func() {
			runOnMain(func() { delete(a.treeLoading, key) })
		})
		fc, home, err := a.ensureFiles(t, snap)
		if err != nil {
			a.treeLoadFailed(t, snap, dir, err)
			return
		}
		if home != "" {
			a.onMainIfCurrent(t, snap, func() {
				if t.fileHome == "" {
					t.fileHome = home
				}
			})
		}
		entries, err := listWithTimeout(t, fc, dir, false)
		if err != nil {
			a.treeLoadFailed(t, snap, dir, err)
			return
		}
		var names []string
		for _, e := range entries {
			if e.IsDir {
				names = append(names, e.Name)
			}
		}
		runOnMain(func() {
			delete(a.treeLoading, key)
			if !a.currentForWriteback(t, snap) {
				return // 已关标签/重连，旧会话的树数据不回写
			}
			if t.tree != nil {
				t.tree.SetChildren(dir, names)
			}
			if a.active() == t {
				a.treeVer.Set(a.treeVer.Peek() + 1)
			}
		})
	}()
}

func (a *app) treeLoadFailed(t *tab, snap sessSnap, dir string, err error) {
	runOnMain(func() {
		delete(a.treeLoading, treeLoadingKey(t, snap.gen, dir))
		if !a.currentForWriteback(t, snap) {
			return // 已关标签/重连，旧会话的失败不回写
		}
		// 失败不记已加载空层：这一层保持未加载，收起再展开/
		// 下次 syncTree 可重试，不把暂时失败固化成空目录。
		if a.active() == t {
			// 独立瞬时提示，不写 t.fileErr 污染文件表状态
			// （下次 showFiles 按文件表自身状态刷新提示条）。
			msg, detail := dirOpenError(dir, err)
			a.fileNotice.Set(msg)
			a.fileNoticeDetail.Set(detail)
			a.treeVer.Set(a.treeVer.Peek() + 1)
		}
	})
}

// mergeUndoRecords 两次清空的撤销记录合并（按 id 去重，新一批在前），
// 第二次清空不把第一次的撤销覆盖掉。
func mergeUndoRecords(prev, removed []transfers.Record) []transfers.Record {
	seen := map[int64]bool{}
	out := make([]transfers.Record, 0, len(prev)+len(removed))
	for _, rec := range append(append([]transfers.Record{}, removed...), prev...) {
		if !seen[rec.ID] {
			seen[rec.ID] = true
			out = append(out, rec)
		}
	}
	return out
}

// clearFinishedTransfers 清空已结束记录；重试入口暂存供撤销恢复，
// 新传输开始才丢弃，不丢界面状态。多次清空的撤销合并。
func (a *app) clearFinishedTransfers() {
	removed := a.transfers.ClearFinished()
	a.transferUndo.Set(mergeUndoRecords(a.transferUndo.Peek(), removed))
	a.transferJobsMu.Lock()
	if a.transferUndoJobs == nil {
		a.transferUndoJobs = map[int64]*transferJob{}
	}
	for _, rec := range removed {
		if job := a.transferJobs[rec.ID]; job != nil {
			a.transferUndoJobs[rec.ID] = job
			delete(a.transferJobs, rec.ID)
		}
	}
	a.transferJobsMu.Unlock()
	a.refreshTransfers()
}

// undoClearTransfers 撤销清空：记录与重试入口一起恢复。
func (a *app) undoClearTransfers() {
	a.transfers.Restore(a.transferUndo.Peek())
	a.transferUndo.Set(nil)
	a.transferJobsMu.Lock()
	if a.transferJobs == nil {
		a.transferJobs = map[int64]*transferJob{}
	}
	for id, job := range a.transferUndoJobs {
		a.transferJobs[id] = job
	}
	a.transferUndoJobs = nil
	a.transferJobsMu.Unlock()
	a.refreshTransfers()
}

// transfersPane 传输页签：表格记录列表，最新在前。
func (a *app) transfersPane() {
	var paneEl ui.Element
	ui.Column().Ref(&paneEl).Style(s.Padding(space5), s.Gap(space4), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
			ui.Text("传输记录").Style(paneHead, s.Grow(1))
			ui.Show(func() bool { return len(a.transferUndo.Get()) > 0 }, func() {
				ui.Text("已清空").Style(muted, s.FontSize(textCaption))
				ui.Button("撤销").Style(btnGhost).OnClick(a.undoClearTransfers)
			})
			ui.Button("清空已完成").Style(btn).
				Disabled(func() bool { return a.finishedTransfers.Get() == 0 }).
				OnClick(a.clearFinishedTransfers)
		})
		ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.transferScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
			ui.Column().Style(s.Gap(0), gutterRight(a.transferScroll, 0)).Children(func() {
				ui.Dynamic(func() { a.transferRows(paneEl) })
			})
		})
	})
}

// 传输表列宽：大小列按最宽「1023.9G / 1023.9G」17 字符量测 136 再留边。
const (
	transferDirW      = 68
	transferProgressW = 120
	transferSizeW     = 144
	transferSpeedW    = 84
	transferStatusW   = 88
	transferTimeW     = 72
	transferActionW   = 36
)

// transferBadgeCount 角标只计需要关注的传输。
func transferBadgeCount(records []transfers.Record) int {
	n := 0
	for _, r := range records {
		switch r.Status {
		case transfers.Running, transfers.Queued, transfers.Failed:
			n++
		}
	}
	return n
}

// transferCols 传输表可选列，窄宽按远程路径→速度→时间隐藏。
type transferCols struct{ remote, speed, time bool }

// transferColsForWidth 按面板宽选列，保文件名至少 140。
func transferColsForWidth(w float32) transferCols {
	switch {
	case w >= 982:
		return transferCols{remote: true, speed: true, time: true}
	case w >= 854:
		return transferCols{speed: true, time: true}
	case w >= 762:
		return transferCols{time: true}
	default:
		return transferCols{}
	}
}

// transferHead 表头：次要灰字浅底，数值列右对齐与表体一致。
func transferHead(cols transferCols) {
	head := func(label string, w float32, end bool) {
		st := s.Of(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1), s.NoShrink(true))
		if w > 0 {
			st = s.Of(st, s.Width(w))
		} else if label == "文件名" {
			st = s.Of(st, s.Grow(1), s.Basis(0), s.MinWidth(140))
		} else {
			st = s.Of(st, s.Grow(1), s.Basis(0), s.MinWidth(0))
		}
		if end {
			st = s.Of(st, s.TextAlign(s.End))
		}
		ui.Text(label).Style(st)
	}
	ui.Row().Style(s.Height(22), s.Padding(0, space4), s.Gap(space4), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
		head("文件名", 0, false)
		head("方向", transferDirW, false)
		if cols.remote {
			head("远程路径", 0, false)
		}
		head("进度", transferProgressW, false)
		head("大小", transferSizeW, true)
		if cols.speed {
			head("速度", transferSpeedW, true)
		}
		head("状态", transferStatusW, true)
		if cols.time {
			head("时间", transferTimeW, true)
		}
		head("操作", transferActionW, true)
	})
}

func (a *app) transferRows(paneEl ui.Element) {
	records := a.transferList.Get()
	if len(records) == 0 {
		emptyState(iconTransfer, "还没有传输记录", "", nil)
		return
	}
	cols := transferColsForWidth(paneEl.Size().Get().Width)
	transferHead(cols)
	compact := func(v int64) string {
		t := files.FormatSize(v)
		for _, u := range []string{" KB", " MB", " GB", " TB"} {
			t = strings.Replace(t, u, u[1:2], 1)
		}
		return t
	}
	for _, rec := range records {
		rec := rec
		verb, dirIcon, dirColor := "上传", iconUpload, cChartTx
		if rec.Dir == transfers.Download {
			verb, dirIcon, dirColor = "下载", iconDownload, cChartRx
		}
		status, statusColor := "", cMuted
		switch rec.Status {
		case transfers.Queued:
			status = "排队中"
		case transfers.Running:
			statusColor = cAccent
			if p := rec.Percent(); p >= 0 {
				status = fmt.Sprintf("传输中 %d%%", p)
			} else {
				status = "传输中"
			}
		case transfers.Done:
			status, statusColor = "已完成", cGreen
		case transfers.Failed:
			status, statusColor = "失败", cRed
		case transfers.Cancelled:
			status = "已取消"
		}
		size := compact(rec.Done)
		if rec.Size > 0 {
			size += " / " + compact(rec.Size)
		}
		speed := "—"
		if (rec.Status == transfers.Running || rec.Status == transfers.Done) && rec.Speed > 0 {
			speed = compact(int64(rec.Speed)) + "/s"
		}
		frac := float32(rec.Percent()) / 100
		if rec.Status == transfers.Queued {
			frac = 0 // 排队中空轨道，不出活动条
		} else if rec.Percent() < 0 {
			frac = -1 // 总量未知，活动条
		}
		ui.Row().Style(fileRow, s.Height(26)).Children(func() {
			ui.Text(rec.Name).Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.Basis(0), s.MinWidth(140), s.MaxLines(1), s.Ellipsis("…")).
				TooltipTruncated().Description(rec.Name)
			ui.Row().Style(s.Width(transferDirW), s.NoShrink(true), s.Gap(space2), s.Align(s.Center)).Children(func() {
				ui.Icon(iconSized(dirIcon, 14)).Style(s.FontSize(textEmphasis), s.TextColor(dirColor), s.NoShrink(true))
				ui.Text(verb).Style(s.FontSize(textCaption), s.TextColor(dirColor), s.NoShrink(true))
			})
			if cols.remote {
				// 远程路径悬停看本地路径，本地信息不丢。
				ui.Text(rec.Remote).Style(muted, mono, s.FontSize(textCaption), s.Grow(1), s.Basis(0), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).
					Tooltip("本地路径：" + rec.Local).Description(rec.Remote)
			}
			ui.Row().Style(s.Width(transferProgressW), s.NoShrink(true)).Children(func() {
				progressBar(float64(frac), verb+" "+rec.Name+" "+status)
			})
			ui.Text(size).Style(muted, mono, s.FontSize(textCaption), s.Width(transferSizeW), s.NoShrink(true), s.TextAlign(s.End), s.MaxLines(1))
			if cols.speed {
				ui.Text(speed).Style(muted, mono, s.FontSize(textCaption), s.Width(transferSpeedW), s.NoShrink(true), s.TextAlign(s.End), s.MaxLines(1))
			}
			st := ui.Text(status).Style(s.FontSize(textCaption), s.Width(transferStatusW), s.NoShrink(true), s.TextAlign(s.End), s.MaxLines(1), s.TextColor(statusColor)).Role(ui.RoleStatus)
			if rec.Note != "" && rec.Err == "" {
				st.Tooltip(rec.Note)
			}
			if rec.Err != "" {
				st.Tooltip(rec.Err).Focusable().Role(ui.RoleButton).Label(status + "，查看原因").OnClick(func() { errorDialogRaw("传输失败 "+rec.Name, "这次传输没有完成。", rec.Err) })
			}
			if cols.time {
				ui.Text(rec.Started.Format("15:04:05")).Style(muted, mono, s.FontSize(textCaption), s.Width(transferTimeW), s.NoShrink(true), s.TextAlign(s.End), s.MaxLines(1))
			}
			ui.Row().Style(s.Width(transferActionW), s.NoShrink(true), s.Justify(s.End)).Children(func() {
				switch {
				case rec.Cancellable && (rec.Status == transfers.Running || rec.Status == transfers.Queued):
					a.iconBtn(iconClose, "取消传输", func() bool { return true }, func() { a.cancelTransfer(rec.ID) })
				case rec.Cancellable && (rec.Status == transfers.Failed || rec.Status == transfers.Cancelled):
					a.iconBtn(iconRefresh, "重试（断点续传）", func() bool { return true }, func() { a.retryTransfer(rec.ID) })
				case rec.Status == transfers.Done:
					if rec.Dir == transfers.Download && rec.Local != "" {
						a.iconBtn(iconFolderOpen, "在文件夹中显示", func() bool { return true }, func() { revealLocal(rec.Local) })
					}
				}
			})
		}).ContextMenu(func(m *ui.Menu) {
			menuStyle(m)
			switch {
			case rec.Cancellable && (rec.Status == transfers.Running || rec.Status == transfers.Queued):
				m.Item("取消传输").Icon(miTrash).OnClick(func() { a.cancelTransfer(rec.ID) })
			case rec.Cancellable && (rec.Status == transfers.Failed || rec.Status == transfers.Cancelled):
				m.Item("重试（断点续传）").Icon(miRefresh).OnClick(func() { a.retryTransfer(rec.ID) })
			case rec.Status == transfers.Done:
				if rec.Dir == transfers.Download && rec.Local != "" {
					m.Item("在文件夹中显示").Icon(miFolder).OnClick(func() { revealLocal(rec.Local) })
				}
			}
		})
	}
}

// revealCmd 组装定位本地文件的命令，GOOS 做参数方便跨平台测。
// Windows 资源管理器 /select，macOS Finder -R，Linux 打开所在目录。
func revealCmd(goos, local string) *exec.Cmd {
	switch goos {
	case "windows":
		return exec.Command("explorer.exe", "/select,"+local)
	case "darwin":
		return exec.Command("open", "-R", local)
	default:
		return exec.Command("xdg-open", filepath.Dir(local))
	}
}

// revealLocal 打开本地文件所在文件夹并选中它（下载完成后定位用）。
func revealLocal(local string) {
	cmd := revealCmd(runtime.GOOS, local)
	if err := cmd.Start(); err != nil {
		errorDialogRaw("打不开文件夹", "没能打开下载文件所在的文件夹。", err.Error())
		return
	}
	go cmd.Wait() // explorer 退出码常为 1，不当失败
}

// commandsPane 命令页签：左侧分类列表（全部 + 各分类带数量），
// 右侧顶部新建命令，下方当前分类的命令按钮。
func (a *app) commandsPane() {
	ui.Row().Style(fill).Children(func() {
		// 左侧分类
		ui.Column().Style(s.Width(156), s.Height(s.Fill), s.Padding(space5, space3, space5, space5), s.Gap(space1),
			s.BorderWidth(0, 1, 0, 0), s.BorderColor(cBorder)).Children(func() {
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.cmdCatScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Column().Style(s.Gap(space1), gutterRight(a.cmdCatScroll, 0)).Children(func() {
					ui.Dynamic(a.cmdGroupList)
				})
			})
			ui.Row().Style(s.Padding(space3, space4, space3, 14), s.Cursor(s.CursorPointer), s.Radius(radiusControl),
				s.BorderWidth(1), s.BorderColor(s.Transparent),
				s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed))).
				Focusable().Role(ui.RoleButton).Label("新建分类").
				OnClick(func() { a.openGroupForm("") }).
				Children(func() {
					ui.Text("＋ 新建分类").Style(s.FontSize(textBody), s.TextColor(cAccent))
				})
		})
		// 右侧命令
		ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.Padding(space5), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Gap(space4), s.Align(s.Center)).Children(func() {
				ui.Button("＋ 新建命令").Style(btn).OnClick(func() {
					a.openCmdForm(a.cmdSelGroup.Peek(), nil)
				})
				ui.Dynamic(func() {
					if hint := a.sendHintText(); hint != "" {
						ui.Text(hint).Style(smallText, s.MaxLines(1))
					}
				})
				ui.Spacer()
				ui.Row().Style(searchRow, s.Padding(0, space3), s.Width(220), s.NoShrink(true)).Children(func() {
					ui.Icon(iconSized(iconSearch, 14)).Style(s.FontSize(textEmphasis), muted, s.NoShrink(true))
					ui.TextInput(a.cmdSearch).Placeholder("搜索...").Label("搜索命令").
						Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0),
							s.Height(26), s.Padding(0), s.BorderWidth(0),
							s.Background(s.Transparent),
							s.Focused(s.BorderColor(s.Transparent)))
				})
			})
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.cmdListScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Column().Style(s.Gap(space5), gutterRight(a.cmdListScroll, 0)).Children(func() {
					ui.Dynamic(a.commandGroups)
				})
			})
		})
	})
}

// cmdGroupList 左侧分类行：全部 + 各分类，带数量，选中淡蓝底。
func (a *app) cmdGroupList() {
	groups := a.cmdGroupsSig.Get()
	total := 0
	for _, g := range groups {
		total += len(g.Commands)
	}
	a.cmdGroupRow("全部", total, a.cmdSelGroup.Get() == "", func() { a.cmdSelGroup.Set("") }, nil)
	for _, g := range groups {
		g := g
		a.cmdGroupRow(g.Name, len(g.Commands), a.cmdSelGroup.Get() == g.Name,
			func() { a.cmdSelGroup.Set(g.Name) },
			func(m *ui.Menu) {
				m.Item("新建命令").Icon(miPlus).OnClick(func() { a.openCmdForm(g.Name, nil) })
				m.Item("重命名").Icon(miEdit).OnClick(func() { a.openGroupForm(g.Name) })
				m.Separator()
				m.Item("删除分类").Icon(miTrash).Danger().OnClick(func() { a.askDeleteGroup(g.Name) })
			})
	}
}

func (a *app) cmdGroupRow(name string, count int, on bool, onClick func(), menu func(*ui.Menu)) {
	style := s.Of(s.Direction(s.Horizontal), s.Height(22), s.Padding(0, 10, 0, 6), s.Gap(space3),
		s.Align(s.Center), s.Radius(radiusControl), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
	nameStyle := s.Of(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
	if on {
		style = s.Of(style, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
		nameStyle = s.Of(nameStyle, s.TextColor(cAccent))
	}
	row := ui.Row().Style(style).Focusable().Role(ui.RoleButton).Label(name).Checked(on).OnClick(onClick)
	if menu != nil {
		row.ContextMenu(menu)
	}
	row.Children(func() {
		barColor := s.Transparent
		if on {
			barColor = cAccent
		}
		ui.Box().Style(s.Width(2), s.Height(16), s.Radius(1), s.Background(barColor), s.NoShrink(true))
		ui.Text(name).Style(nameStyle).TooltipTruncated().Description(name)
		ui.Text(fmt.Sprint(count)).Style(smallText, mono)
	})
}

// commandGroups 右侧命令按钮：选了分组只显示那组，「全部」按分组分段。
func (a *app) commandGroups() {
	groups := a.cmdGroupsSig.Get()
	sel := a.cmdSelGroup.Get()
	query := strings.ToLower(strings.TrimSpace(a.cmdSearch.Get()))
	if len(groups) == 0 {
		emptyState(iconCommand, "还没有快捷命令", "", func() {
			ui.Button("＋ 新建命令").Style(btn).OnClick(func() { a.openCmdForm("", nil) })
		})
		return
	}
	for _, g := range groups {
		if sel != "" && g.Name != sel {
			continue
		}
		g := g
		ui.Column().Style(s.Gap(space3)).Children(func() {
			if sel == "" {
				ui.Text(g.Name).Style(paneHead)
			}
			shown := 0
			for _, c := range g.Commands {
				if query == "" || strings.Contains(strings.ToLower(c.Name), query) ||
					strings.Contains(strings.ToLower(c.Command), query) {
					shown++
				}
			}
			if len(g.Commands) == 0 {
				ui.Text("这个分类还没有命令。").Style(muted, s.FontSize(textCaption))
			} else if shown == 0 && sel != "" {
				ui.Text("没有匹配的命令。").Style(muted, s.FontSize(textCaption))
			}
			ui.Row().Style(s.Wrap(true), s.Gap(space3)).Children(func() {
				for _, c := range g.Commands {
					c := c
					if query != "" && !strings.Contains(strings.ToLower(c.Name), query) &&
						!strings.Contains(strings.ToLower(c.Command), query) {
						continue
					}
					// 卡片：名称在上、命令预览在下。不用 Disabled：禁用会挡
					// 右键编辑，未连接只变淡、点击无操作。
					nameColor := cText
					if commands.NeedsConfirm(c.Name) {
						nameColor = cRed
					}
					ui.Column().Style(s.Width(240), s.Padding(10, 12), s.Gap(4),
						s.Background(cPanel), s.BorderWidth(1), s.BorderColor(cBorder),
						s.Radius(radiusControl), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)),
						s.Dynamic(func() s.Attr {
							if !canSend(a.active()) {
								return s.Opacity(0.55)
							}
							return s.Opacity(1)
						})).Focusable().Role(ui.RoleButton).Label(c.Name).
						Tooltip(c.Command).
						OnClick(func() { a.sendQuick(c) }).Children(func() {
						ui.Text(c.Name).Style(s.FontSize(textBody), s.TextColor(nameColor),
							s.MaxLines(1), s.Ellipsis("…"))
						ui.Text(c.Command).Style(mono, s.FontSize(textCaption), s.TextColor(cMuted),
							s.MaxLines(1), s.Ellipsis("…"))
					}).
						ContextMenu(func(m *ui.Menu) {
							menuStyle(m)
							m.Item("编辑").Icon(miEdit).OnClick(func() { a.openCmdForm(g.Name, &c) })
							m.Item("复制命令").Icon(miCopy).
								OnClick(func() { mygo.Clipboard.WriteText(c.Command) })
							others := []string{}
							for _, og := range a.cmdGroupsSig.Peek() {
								if og.Name != g.Name {
									others = append(others, og.Name)
								}
							}
							move := m.Submenu("移动到", func(sub *ui.Menu) {
								menuStyle(sub)
								for _, name := range others {
									name := name
									sub.Item(name).OnClick(func() { a.moveCommand(g.Name, c, name) })
								}
							}).Icon(miFolder)
							move.Disabled(len(others) == 0)
							m.Separator()
							m.Item("删除").Icon(miTrash).Danger().
								OnClick(func() { a.askDeleteCommand(g.Name, c.Name) })
						})
				}
			})
		})
	}
}

// startTransfer 登记一条不可取消的传输并刷新列表，返回记录 id
// （后台可调用）。编辑器保存直接跑，不进队列、不显示取消按钮。
func (a *app) startTransfer(dir transfers.Direction, name, local, remote string, size int64) int64 {
	a.clearTransferUndo()
	id := a.transfers.StartUncancellable(dir, name, local, remote, size)
	a.refreshTransfers()
	return id
}

// clearTransferUndo 新传输开始时丢弃清空撤销（含暂存的重试入口）。
func (a *app) clearTransferUndo() {
	runOnMain(func() {
		a.transferUndo.Set(nil)
		a.transferJobsMu.Lock()
		a.transferUndoJobs = nil
		a.transferJobsMu.Unlock()
	})
}

// maxActiveTransfers 排队+进行中传输上限。
const maxActiveTransfers = 200

// transferJob 一条传输的身份与取消/重试入口。tab+gen 是入队时
// 的会话身份；执行时按当前快照注入客户端，不捕获旧 fc/sess。
type transferJob struct {
	tab      *tab
	gen      int64
	identity string // 入队时会话身份（指纹+hostport+用户），重试比对防传错服务器
	cancel   context.CancelFunc
	retry    func()
	retried  bool
}

// onceDone 把 done 包成只调用一次：重试复用同一 done 时，
// 收尾回调（弹窗/刷新）不重复触发。
func onceDone(done func(err error)) func(err error) {
	if done == nil {
		return nil
	}
	var once sync.Once
	return func(err error) { once.Do(func() { done(err) }) }
}

// retryIdentityOK 重试时当前会话身份是否与入队时一致。
// 任一为空（旧登记/无会话）不拦，交给执行时 stale 检查收尾。
func retryIdentityOK(jobIdentity, curIdentity string) bool {
	return jobIdentity == "" || curIdentity == "" || jobIdentity == curIdentity
}

// gateKeyFor 传输目标串行门键：下载按本地路径；上传按
// 会话身份+远程路径，不同服务器同路径不互相串行等待。
func gateKeyFor(dir transfers.Direction, local, remote, identity string) string {
	switch {
	case dir == transfers.Download && local != "":
		return "dl:" + local
	case dir == transfers.Upload && remote != "":
		return "up:" + identity + "\x00" + remote
	}
	return ""
}

// sessIdentity 快照的会话身份（传输门命名空间用），无会话为空。
func sessIdentity(snap sessSnap) string {
	if snap.sess == nil {
		return ""
	}
	return snap.sess.Identity()
}

// acquireRemoteGate 远程目标串行门：编辑器保存/删除/重命名/新建/
// chmod/快速删除与上传共用同一门（命名空间与 gateKeyFor 上传一致，
// 含会话 identity），同目标及嵌套目标不与传输并发写。paths 多个
// 时一次登记全部（重命名新旧路径），不逐个拿门防交叉死锁。
// 等待受 ctx 约束，调用方给上限。
func (a *app) acquireRemoteGate(ctx context.Context, identity string, paths ...string) (func(), error) {
	var cleaned []string
	for _, p := range paths {
		if p != "" {
			cleaned = append(cleaned, path.Clean(p))
		}
	}
	if len(cleaned) == 0 {
		return func() {}, nil
	}
	return a.targetGate().acquireEntry(ctx,
		&gateEntry{ns: "up\x00" + identity, paths: cleaned})
}

// queueTransfer 登记排队并在后台等槽运行，done 在收尾后调用（可空）。
// 并行上限读设置，失败不堵队列；可取消，失败/取消后可重试续传。
// expectGen 是意图产生时（确认弹窗前）捕获的会话代数，>0 时执行前
// 代数变了按已取消收尾并由 done 提示，不落到新会话；<=0 时入队时
// 捕获当前代数（重试用，重试意图产生在点击重试时）。
// run 在真正执行时拿到当前会话的 fc/sess。
func (a *app) queueTransfer(t *tab, expectGen int64, dir transfers.Direction, name, local, remote string, size int64,
	run func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error, done func(err error)) {
	a.clearTransferUndo()
	done = onceDone(done)
	snap := t.snapshot()
	identity := ""
	if snap.sess != nil && (expectGen <= 0 || expectGen == snap.gen) {
		identity = snap.sess.Identity()
	}
	if expectGen > 0 {
		snap.gen = expectGen
	}
	// 排队+进行中上限：超了记一条失败并走 done，不静默丢、不无限起 goroutine。
	a.transferJobsMu.Lock()
	active := 0
	for _, rec := range a.transfers.List() {
		if rec.Status == transfers.Queued || rec.Status == transfers.Running {
			active++
		}
	}
	if active >= maxActiveTransfers {
		id := a.transfers.StartQueued(dir, name, local, remote, size)
		a.transferJobsMu.Unlock()
		err := fmt.Errorf("排队和进行中的传输已达上限 %d 条，等完成一些再添加", maxActiveTransfers)
		a.finishTransfer(id, err)
		if done != nil {
			done(err)
		}
		return
	}
	// StartQueued 与 job 登记同锁：中间不解锁，取消/重试/prune
	// 不会看到「有记录没入口」的空窗。
	ctx, cancel := context.WithCancel(context.Background())
	id := a.transfers.StartQueued(dir, name, local, remote, size)
	if a.transferJobs == nil {
		a.transferJobs = map[int64]*transferJob{}
	}
	a.transferJobs[id] = &transferJob{tab: t, gen: snap.gen, identity: identity, cancel: cancel, retry: func() {
		a.queueTransfer(t, 0, dir, name, local, remote, size, run, done)
	}}
	a.transferJobsMu.Unlock()
	a.refreshTransfers()
	go func() {
		defer recoverPanic("传输")
		// panic 也要收尾记录，否则永久「进行中」。
		// 注册顺序在 recoverPanic 之后，panic 时先收尾再抛给它记日志。
		defer func() {
			if r := recover(); r != nil {
				err := fmt.Errorf("传输内部错误：%v", r)
				a.finishTransfer(id, err)
				if done != nil {
					done(err)
				}
				panic(r)
			}
		}()
		// 意图已过期（确认弹窗期间断开/重连）：不占门与槽，直接取消收尾。
		if cur := t.snapshot(); a.closed.Load() || cur.closed || cur.gen != snap.gen || cur.sess == nil {
			err := staleErr()
			a.finishTransfer(id, err)
			if done != nil {
				done(err)
			}
			return
		}
		// 同一目标的传输在队列层先串行：下载按本地路径、上传按远程
		// 路径认目标（跨标签同服务器也串行，宁可多等不共写 .part）。
		gateKey := gateKeyFor(dir, local, remote, identity)
		if gateKey != "" {
			release, err := a.targetGate().acquire(ctx, gateKey)
			if err != nil {
				a.finishTransfer(id, err)
				if done != nil {
					done(err)
				}
				return
			}
			defer release()
		}
		err := a.transferQueue.RunContext(ctx, func() error {
			cur := t.snapshot()
			if a.closed.Load() || cur.closed || cur.gen != snap.gen || cur.sess == nil {
				return staleErr() // 已关标签/断开/重连，旧任务不执行
			}
			fc, home, err := a.ensureFilesCtx(ctx, t, cur)
			if err != nil {
				return err
			}
			if home != "" { // 传输先建客户端时 home 也落到标签，文件面板不列「.」
				a.onMainIfCurrent(t, cur, func() {
					if t.fileHome == "" {
						t.fileHome = home
					}
				})
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if cur2 := t.snapshot(); cur2.closed || cur2.gen != snap.gen {
				return staleErr()
			}
			release := t.acquireFilesUse(fc) // 列目录超时毒化时等传输用完才关客户端
			defer release()
			a.transfers.MarkRunning(id)
			a.refreshTransfers()
			return run(ctx, id, fc, cur.sess)
		})
		a.finishTransfer(id, err)
		if done != nil {
			done(err)
		}
	}()
}

// cancelTabTransfers 取消某标签全部排队/进行中的传输（关标签、
// 断开、重连时调用），记录按已取消收尾，不留假失败。
func (a *app) cancelTabTransfers(t *tab) {
	a.cancelOneOffs(t)
	a.transferJobsMu.Lock()
	var cancels []context.CancelFunc
	for _, job := range a.transferJobs {
		if job.tab == t {
			cancels = append(cancels, job.cancel)
		}
	}
	a.transferJobsMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// cancelAllTransfers 关窗时取消全部标签的传输。
func (a *app) cancelAllTransfers() {
	a.transferJobsMu.Lock()
	var cancels []context.CancelFunc
	for _, job := range a.transferJobs {
		cancels = append(cancels, job.cancel)
	}
	a.transferJobsMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// targetGate 目标串行门：同一目标与嵌套目标（目录传输与其中
// 单文件）在队列层先串行，不占传输槽等 .part 锁。下载路径按
// 本地文件系统归一（Windows 不分大小写），上传远程路径保留大小写。
type targetGate struct {
	mu      sync.Mutex
	held    []*gateEntry
	waiters []*gateEntry
	changed chan struct{}
}

type gateEntry struct {
	ns    string
	paths []string
}

func newTargetGate() *targetGate {
	return &targetGate{changed: make(chan struct{})}
}

func (a *app) targetGate() *targetGate {
	a.transferJobsMu.Lock()
	defer a.transferJobsMu.Unlock()
	if a.transferGate == nil {
		a.transferGate = newTargetGate()
	}
	return a.transferGate
}

func gateKeyParts(key string) (string, string) {
	if strings.HasPrefix(key, "dl:") || !strings.HasPrefix(key, "up:") {
		// 本地目标保守按不分大小写认（Windows 为主），宁可多等。
		p := strings.ReplaceAll(strings.TrimPrefix(key, "dl:"), `\`, "/")
		return "dl", strings.ToLower(path.Clean(p))
	}
	p := strings.TrimPrefix(key, "up:")
	if i := strings.Index(p, "\x00"); i >= 0 {
		// 上传门键含会话身份：命名空间带身份，路径只取远程部分。
		return "up\x00" + p[:i], path.Clean(p[i+1:])
	}
	return "up", path.Clean(p)
}

func (g *targetGate) acquire(ctx context.Context, key string) (func(), error) {
	ns, p := gateKeyParts(key)
	return g.acquireEntry(ctx, &gateEntry{ns: ns, paths: []string{p, p + ".part", p + ".part.meta"}})
}

func (g *targetGate) acquireEntry(ctx context.Context, entry *gateEntry) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.waiters = append(g.waiters, entry)
	for {
		if err := ctx.Err(); err != nil {
			removeGateEntry(&g.waiters, entry)
			g.broadcastLocked()
			g.mu.Unlock()
			return nil, err
		}
		if !g.conflictLocked(entry) {
			removeGateEntry(&g.waiters, entry)
			g.held = append(g.held, entry)
			g.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					g.mu.Lock()
					removeGateEntry(&g.held, entry)
					g.broadcastLocked()
					g.mu.Unlock()
				})
			}, nil
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		g.mu.Lock()
	}
}

func (g *targetGate) broadcastLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

func removeGateEntry(list *[]*gateEntry, entry *gateEntry) {
	for i, e := range *list {
		if e == entry {
			*list = append((*list)[:i], (*list)[i+1:]...)
			return
		}
	}
}

func (g *targetGate) conflictLocked(entry *gateEntry) bool {
	for _, other := range g.held {
		if gateEntriesConflict(entry, other) {
			return true
		}
	}
	for _, other := range g.waiters {
		if other == entry {
			break
		}
		if gateEntriesConflict(entry, other) {
			return true
		}
	}
	return false
}

func gateEntriesConflict(a, b *gateEntry) bool {
	if a.ns != b.ns {
		return false
	}
	for _, pa := range a.paths {
		for _, pb := range b.paths {
			if gatePathsOverlap(pa, pb) {
				return true
			}
		}
	}
	return false
}

func gatePathsOverlap(a, b string) bool {
	a = strings.TrimSuffix(a, "/")
	b = strings.TrimSuffix(b, "/")
	if a == "" {
		a = "/"
	}
	if b == "" {
		b = "/"
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// cancelTransfer 取消一条排队/进行中的传输，已传部分留 .part。
func (a *app) cancelTransfer(id int64) {
	a.transferJobsMu.Lock()
	job := a.transferJobs[id]
	a.transferJobsMu.Unlock()
	if job != nil {
		job.cancel()
	}
}

// retryTransfer 失败/已取消的传输重新入队，.part 断点续传。
func (a *app) retryTransfer(id int64) {
	a.transferJobsMu.Lock()
	job := a.transferJobs[id]
	a.transferJobsMu.Unlock()
	if job == nil || job.retry == nil {
		return
	}
	// 会话身份变了（重连到别的服务器/用户）不重试，防传错机器；
	// 不消耗重试次数，切回原服务器还能重试。
	curIdentity := ""
	if job.tab != nil {
		if cur := job.tab.snapshot(); cur.sess != nil && !cur.closed {
			curIdentity = cur.sess.Identity()
		}
	}
	if !retryIdentityOK(job.identity, curIdentity) {
		errorDialog("不能重试", "当前连接和这条传输原来的服务器不一致，为防传错机器已取消重试。切回原来的连接再试。")
		return
	}
	a.transferJobsMu.Lock()
	if job.retried {
		a.transferJobsMu.Unlock()
		return // 同一条记录只重试一次，连点不生成重复传输
	}
	job.retried = true
	retry := job.retry
	a.transferJobsMu.Unlock()
	retry()
}

// transferNote 续传提示写进记录，状态列悬停可见。
func (a *app) transferNote(id int64) files.NoteFunc {
	return func(note string) {
		a.transfers.SetNote(id, note)
		a.refreshTransfersProgress()
	}
}

// isCancelErr 是否用户取消（不弹失败框）。
func isCancelErr(err error) bool { return errors.Is(err, context.Canceled) }

// finishTransfer 收尾一条传输并刷新列表（后台可调用）。
func (a *app) finishTransfer(id int64, err error) {
	a.transfers.Finish(id, err)
	if err == nil {
		// 成功不需要重试入口，删 job 防只增不减。
		a.transferJobsMu.Lock()
		delete(a.transferJobs, id)
		a.transferJobsMu.Unlock()
	}
	a.pruneTransferJobs()
	a.refreshTransfers()
	if err == nil && a.getSettings().TransferNotify {
		name := ""
		for _, r := range a.transfers.List() {
			if r.ID == id {
				name = r.Name
			}
		}
		mygo.NewNotification(mygo.NotificationOptions{
			Title: "传输完成", Body: name,
		}).Show()
	}
}

// pruneTransferJobs 删掉记录已不存在（被上限淘汰）的重试入口；
// 还在列表里或清空撤销暂存中的保留，撤销后仍可重试。
func (a *app) pruneTransferJobs() {
	alive := map[int64]bool{}
	for _, rec := range a.transfers.List() {
		alive[rec.ID] = true
	}
	a.transferJobsMu.Lock()
	defer a.transferJobsMu.Unlock()
	for id := range a.transferJobs {
		if !alive[id] {
			delete(a.transferJobs, id)
		}
	}
}

// transferRefresher 进度刷新全局节流：250ms 内只刷一次，尾随
// 保证最终状态刷到；终态/结构变化走 immediate 立即刷并取消尾随。
type transferRefresher struct {
	mu       sync.Mutex
	interval time.Duration
	now      func() time.Time
	after    func(time.Duration, func())
	flush    func()
	last     time.Time
	pending  bool
	gen      int
}

func newTransferRefresher(interval time.Duration, flush func()) *transferRefresher {
	return &transferRefresher{interval: interval, flush: flush, now: time.Now,
		after: func(d time.Duration, fn func()) { time.AfterFunc(d, fn) }}
}

func (r *transferRefresher) progress() {
	r.mu.Lock()
	now := r.now()
	if r.last.IsZero() || now.Sub(r.last) >= r.interval {
		r.last, r.pending = now, false
		r.gen++
		r.mu.Unlock()
		r.flush()
		return
	}
	if !r.pending {
		r.pending = true
		r.gen++
		gen := r.gen
		wait := r.interval - now.Sub(r.last)
		r.after(wait, func() {
			r.mu.Lock()
			if gen != r.gen || !r.pending {
				r.mu.Unlock()
				return
			}
			r.pending, r.last = false, r.now()
			r.mu.Unlock()
			r.flush()
		})
	}
	r.mu.Unlock()
}

func (r *transferRefresher) immediate() {
	r.mu.Lock()
	r.gen++
	r.pending, r.last = false, r.now()
	r.mu.Unlock()
	r.flush()
}

func (a *app) refresher() *transferRefresher {
	a.transferRefreshMu.Lock()
	defer a.transferRefreshMu.Unlock()
	if a.transferRefresh == nil {
		a.transferRefresh = newTransferRefresher(250*time.Millisecond, a.flushTransfers)
	}
	return a.transferRefresh
}

// refreshTransfers 终态/结构变化立即刷（开始/排队/完成/失败/取消/
// 清空/撤销/切到传输页），主线程外调用也安全。
func (a *app) refreshTransfers() { a.refresher().immediate() }

// refreshTransfersProgress 进度/备注走全局节流合并。
func (a *app) refreshTransfersProgress() { a.refresher().progress() }

// flushTransfers 把记录快照送到界面：角标总是更新，列表只在
// 传输页可见时重建（不在传输页不白建 200 行）。
func (a *app) flushTransfers() {
	// 快照在主线程闭包内取：并发刷新不会旧列表覆盖新列表。
	runOnMain(func() {
		records := a.transfers.List()
		if a.transferBadge != nil {
			a.transferBadge.Set(transferBadgeCount(records))
		}
		if a.finishedTransfers != nil {
			a.finishedTransfers.Set(a.transfers.FinishedCount())
		}
		if a.bottomTab == nil || a.bottomTab.Peek() == bottomTransfers {
			a.transferList.Set(records)
		}
	})
}

// serviceCounts 按原始状态计数：只有 running 算运行中，
// exited/inactive 等不冒充运行中。
func serviceCounts(svcs []monitor.Service) (failed, running int) {
	for _, sv := range svcs {
		switch sv.State {
		case "failed":
			failed++
		case "running":
			running++
		}
	}
	return failed, running
}

// serviceLabel 服务状态显示：running/failed 给中文，其余显示原始状态。
func serviceLabel(state string) (dot, fg s.Color, label string) {
	switch state {
	case "running":
		return cGreen, cText, "运行中"
	case "failed":
		return cRed, cRed, "失败"
	case "":
		return cMuted, cText, "未知"
	default:
		return cMuted, cText, state
	}
}

// servicesPane 服务页签：多列列表，失败排前面，顶部汇总+搜索。
// 数据跟监控慢频采（30 秒），非 systemd 机器显示空状态。
func (a *app) servicesPane() {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill),
		s.Padding(space5), s.Gap(space3)).Children(func() {
		ui.Dynamic(func() {
			svcs := a.mon().services
			status := a.mon().status
			if len(svcs) == 0 {
				title := "暂无服务数据"
				if strings.HasPrefix(status, "已断开") {
					title = "已断开"
				}
				emptyState(iconActivity, title, "", nil)
				return
			}
			if status != "" {
				// 断开/过期时旧服务列表带标注，不冒充实时状态。
				color := cRed
				if a.mon().stale {
					color = cOrange
				}
				ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
					ui.Icon(iconSized(iconInfo, 14)).Style(s.FontSize(textCaption), s.TextColor(color), s.NoShrink(true))
					ui.Text(status).Style(s.FontSize(textCaption), s.TextColor(color), s.MaxLines(1)).Role(ui.RoleStatus)
				})
			}
			failed, running := serviceCounts(svcs)
			ui.Row().Style(s.Gap(space2), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Width(7), s.Height(7), s.Radius(4),
					s.Background(cGreen), s.NoShrink(true))
				ui.Text(fmt.Sprintf("%d 运行中", running)).
					Style(s.FontSize(textCaption), s.TextColor(cMuted), s.MaxLines(1))
				if failed > 0 {
					ui.Row().Style(s.Width(7), s.Height(7), s.Radius(4),
						s.Background(cRed), s.NoShrink(true), s.Margin(0, 0, 0, space3))
					ui.Text(fmt.Sprintf("%d 失败", failed)).
						Style(s.FontSize(textCaption), s.TextColor(cRed), s.MaxLines(1))
				}
				ui.Text("· 每 30 秒刷新").Style(smallText, s.MaxLines(1), s.NoShrink(true))
				ui.Spacer()
				ui.Row().Style(searchRow, s.Padding(0, space3), s.Width(220), s.NoShrink(true)).Children(func() {
					ui.Icon(iconSized(iconSearch, 14)).Style(s.FontSize(textEmphasis), muted, s.NoShrink(true))
					ui.TextInput(a.svcSearch).Placeholder("搜索...").Label("搜索服务").
						Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0),
							s.Height(26), s.Padding(0), s.BorderWidth(0),
							s.Background(s.Transparent),
							s.Focused(s.BorderColor(s.Transparent)))
				})
			})
			query := strings.ToLower(strings.TrimSpace(a.svcSearch.Get()))
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).
				Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Row().Style(s.Wrap(true), s.Gap(space5)).Children(func() {
					for _, pass := range []bool{true, false} {
						for _, sv := range svcs {
							if (sv.State == "failed") != pass {
								continue
							}
							if query != "" && !strings.Contains(strings.ToLower(sv.Name), query) {
								continue
							}
							dot, fg, state := serviceLabel(sv.State)
							ui.Row().Style(s.Width(360), s.Gap(space2), s.Align(s.Center),
								s.Height(monRowH+6), s.Padding(0, space2),
								s.BorderWidth(0, 0, 1, 0), s.BorderColor(cBorder)).Children(func() {
								ui.Row().Style(s.Width(7), s.Height(7), s.Radius(4),
									s.Background(dot), s.NoShrink(true))
								ui.Text(sv.Name).Style(mono, s.FontSize(textCaption),
									s.TextColor(fg), s.Grow(1), s.MinWidth(0),
									s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated()
								ui.Text(state).Style(s.FontSize(textCaption),
									s.TextColor(cMuted), s.NoShrink(true), s.MaxLines(1))
							})
						}
					}
				})
			})
		})
	})
}
