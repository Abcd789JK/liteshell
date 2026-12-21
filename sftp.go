// SFTP 文件面板：每标签一个客户端跑在同一条 SSH 连接上。
// 网络操作都在后台 goroutine，界面更新一律回主线程。
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 工具栏图标见 icons_lucide.go（Lucide 子集）。

// iconBtn 紧凑图标按钮，tooltip 说明用途。
func (a *app) iconBtn(icon *ui.SVG, tip string, enabled func() bool, onClick func()) {
	a.iconBtnSized(icon, tip, 15, enabled, onClick, nil)
}

// iconBtnRef 同 iconBtn，多存一个元素引用（F6 轮换焦点用）。
func (a *app) iconBtnRef(icon *ui.SVG, tip string, enabled func() bool, onClick func(), ref *ui.Element) {
	a.iconBtnSized(icon, tip, 15, enabled, onClick, ref)
}

// iconBtnSized 同 iconBtnRef，图标尺寸可调（文件夹字形偏小，单独放大）。
func (a *app) iconBtnSized(icon *ui.SVG, tip string, size float64, enabled func() bool, onClick func(), ref *ui.Element) {
	row := ui.Row()
	if ref != nil {
		row.Ref(ref)
	}
	row.Style(toolBtn).Focusable().Role(ui.RoleButton).Label(tip).Tooltip(tip).
		Disabled(func() bool { return !enabled() }).
		OnClick(func() {
			if enabled() {
				onClick()
			}
		}).
		Children(func() {
			ui.Icon(iconSized(icon, size)).Style(s.FontSize(textTitle))
		})
}

// fileToolbar 文件页签通栏工具栏：地址框弹性占满，右侧常用图标，
// 其余操作在右键菜单；窄窗先缩搜索框再缩地址框，不折行。
func (a *app) fileToolbar() {
	ready := func() bool { return a.fileReady.Get() }
	sel := func() bool { return a.fileReady.Get() && a.fileSel.Get() != "" }
	ui.Row().Style(s.Padding(space5, space5, space4), s.Gap(space2), s.Align(s.Center)).Children(func() {
		ui.TextInput(a.filePath).Placeholder("远程路径，回车跳转").
			OnSubmit(a.gotoPath).Label("远程路径").Style(inputStyle, s.Basis(300), s.Grow(1), s.MinWidth(80), mono).Ref(&a.fileAddrEl)
		// 收起态只有搜索图标；展开态是中等宽搜索框（放大镜+输入+关闭），
		// 输入即过滤当前目录，收起清空过滤。
		ui.Show(func() bool { return !a.fileSearch.Get() }, func() {
			a.iconBtn(iconSearch, "搜索文件", ready, func() { a.fileSearch.Set(true) })
		})
		ui.Show(func() bool { return a.fileSearch.Get() }, func() {
			ui.Row().Style(searchRow, fadeIn150, s.Padding(0, space2, 0, space4),
				s.Basis(340), s.Shrink(3), s.MinWidth(100)).Children(func() {
				ui.Icon(iconSized(iconSearch, 14)).Style(s.FontSize(textEmphasis), muted, s.NoShrink(true))
				ui.TextInput(a.fileFilter).Placeholder("搜索文件").Label("搜索文件").
					Style(s.FontSize(textBody), s.TextColor(cText), s.Grow(1), s.MinWidth(0),
						s.Height(26), s.Padding(0), s.BorderWidth(0),
						s.Background(s.Transparent),
						s.Focused(s.BorderColor(s.Transparent))).Focus()
				a.iconBtn(iconClose, "关闭搜索", func() bool { return true }, func() {
					a.fileSearch.Set(false)
					a.fileFilter.Set("")
				})
			})
		})
		a.iconBtn(iconUp, "上一级", ready, func() {
			if t := a.active(); t != nil {
				a.loadDir(t, files.Parent(t.fileDir))
			}
		})
		a.iconBtn(iconRefresh, "刷新", ready, a.refreshFiles)
		a.iconBtn(iconHome, "回到 home", ready, func() {
			if t := a.active(); t != nil {
				a.loadDir(t, t.fileHome)
			}
		})
		ui.Row().Style(s.Width(1), s.Height(18), s.Background(cBorder),
			s.Margin(0, 3), s.NoShrink(true))
		a.iconBtn(iconUpload, "上传文件", ready, a.uploadFiles)
		a.iconBtn(iconDownload, "下载", sel, func() {
			if t, e, ok := a.selectedEntry(); ok {
				a.downloadEntry(t, e)
			}
		})
		ui.Checkbox(a.followCd, "跟随终端目录").Tooltip("跟随终端目录变化").
			Style(muted, s.FontSize(textCaption), s.NoShrink(true))
	})
}

// refreshFiles 刷新当前目录与目录树该层。
func (a *app) refreshFiles() {
	if t := a.active(); t != nil {
		// 手动刷新跳过目录缓存真列，文件表和目录树共用这次结果。
		a.loadDirMode(t, t.fileDir, navFresh)
	}
}

// sftpPane 文件页签右侧文件列表（工具栏通栏在 bottom.go 的 filesPane，
// 目录树在左）。没有底部状态栏，底部不留内边距，行填满到最底边
// （和目录树一样最后一行半截露着，不留空白带）。
func (a *app) sftpPane() {
	ui.Column().Ref(&a.filePaneEl).Style(s.Padding(0, space5, 0), s.Gap(space4), s.Width(s.Fill), s.Height(s.Fill)).
		Children(func() {
			// 没有状态栏：只有未连接/加载中时出一行消息，平时不占高度。
			// 目录打开失败走下面提示条，不出红字长句。传输进度在传输页看。
			ui.Show(func() bool { return a.fileMsg.Get() != "" }, func() {
				ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
					ui.Show(func() bool {
						msg := a.fileMsg.Get()
						return strings.Contains(msg, "加载中") || strings.Contains(msg, "连接 SFTP")
					}, func() { spinner("加载中") })
					ui.Text(func() string { return a.fileMsg.Get() }).
						Style(s.FontSize(textCaption), s.MaxLines(1), s.TextColor(cMuted)).Role(ui.RoleStatus)
				})
			})
			// 目录打开失败提示条：浅底一行人话，点开看原始错误，
			// 可关闭；当前目录列表不清空、不跳走。
			ui.Show(func() bool { return a.fileNotice.Get() != "" }, func() {
				ui.Row().Style(s.Gap(space3), s.Align(s.Center), s.Padding(6, 8, 6, 12),
					s.Background(cWarnBg), s.BorderWidth(1), s.BorderColor(cWarnBorder), s.Radius(radiusControl)).Children(func() {
					ui.Icon(iconSized(iconInfo, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cOrange), s.NoShrink(true))
					ui.Text(func() string { return a.fileNotice.Get() }).
						Tooltip(a.fileNoticeDetail.Get()).Focusable().Role(ui.RoleButton).Label("查看原始错误").
						OnClick(func() { errorDialogRaw("目录打开失败", a.fileNotice.Peek(), a.fileNoticeDetail.Peek()) }).
						Style(s.FontSize(textCaption), s.TextColor(cText), s.Grow(1), s.MinWidth(0), s.MaxLines(1))
					a.iconBtn(iconClose, "关闭提示", func() bool { return true }, func() {
						if t := a.active(); t != nil {
							t.fileErr, t.fileErrDetail = "", ""
						}
						a.fileNotice.Set("")
						a.fileNoticeDetail.Set("")
					})
				})
			})
			ui.Dynamic(func() { a.fileTable() })
		})
}

// navHistory 后退/前进，加载成功才移动历史指针。
func (a *app) navHistory(back bool) {
	t := a.active()
	if t == nil || t.files == nil || t.fileLoading {
		return
	}
	var dir string
	var ok bool
	if back {
		dir, ok = t.fileHist.BackTarget()
	} else {
		dir, ok = t.fileHist.ForwardTarget()
	}
	if !ok {
		return
	}
	mode := navForward
	if back {
		mode = navBack
	}
	a.loadDirMode(t, dir, mode)
}

// fileTable 文件列表：框架虚拟表格（大目录只建可见行），列宽可拖、
// 表头点排序、单击选中、双击打开、右键菜单。排序仍走 files.SortBy
// （目录永远在前），框架只管表头箭头与列宽。
func (a *app) fileTable() {
	// 表头排序同步到 fileSort，列表按它排。
	ui.Effect(func() {
		o := a.fileOrder.Get()
		key := files.SortName
		switch o.Column {
		case "size":
			key = files.SortSize
		case "time":
			key = files.SortTime
		}
		v := int(key) * 2
		if o.Descending {
			v++
		}
		if a.fileSort.Peek() != v {
			a.fileSort.Set(v)
		}
	})
	// 选中同步回标签，换标签回来还在。
	ui.Effect(func() {
		name := a.fileSel.Get()
		if t := a.active(); t != nil {
			t.fileSel = name
		}
	})
	// 列宽拖拽调过就存 settings，重启恢复；没调过用默认布局。
	ui.Effect(func() {
		layout := a.fileColLayout.Get()
		cur := a.getSettings().FileColumnWidths
		same := len(layout.Widths) == len(cur)
		if same {
			for id, width := range layout.Widths {
				if cur[id] != width {
					same = false
				}
			}
		}
		if !same {
			widths := layout.Widths
			a.updateSettings(func(st *settings.Settings) { st.FileColumnWidths = widths })
		}
	})
	// 列下限保证识别列不被挤没：文件名 140、类型 64、权限 92；
	// 窄宽挤压时修改时间先让步（分配顺序里排最后），截断带省略号悬停看全。
	// 文件名封顶 420：宽窗多余宽度留白在右侧，右列跟在文件名后不贴右缘。
	// 默认文件名封顶 420；手动拖宽可到 1200（太长自己调），各列都能拖。
	cols := []ui.TableColumn{
		{Title: "文件名", ID: "name", Width: 420, MinWidth: 140, MaxWidth: 1200, Sortable: true},
		{Title: "大小", ID: "size", Width: 82, MinWidth: 74, MaxWidth: 400, Sortable: true, Align: s.End},
		{Title: "类型", ID: "type", Width: 74, MinWidth: 64, MaxWidth: 400},
		{Title: "修改时间", ID: "time", Width: 152, MinWidth: 96, MaxWidth: 400, Sortable: true},
		{Title: "权限", ID: "mode", Width: 92, MinWidth: 92, MaxWidth: 400},
		{Title: "用户组", ID: "owner", Width: 78, MinWidth: 70, MaxWidth: 400},
	}
	if paneW := a.filePaneEl.Size().Get().Width; paneW > 0 {
		avail := paneW - 24
		user := a.fileColLayout.Peek().Widths
		var minSum, wantSum float32
		for _, c := range cols {
			minSum += c.MinWidth
			want := c.Width
			if v, ok := user[c.ID]; ok {
				want = v
			}
			wantSum += min(max(want, c.MinWidth), c.MaxWidth)
		}
		if wantSum > avail {
			// 先保各列下限，余量按大小/权限/用户组/类型/文件名补，修改时间最后。
			extra := max(avail-minSum, 0)
			for _, i := range []int{1, 4, 5, 2, 0, 3} {
				want := cols[i].Width
				if v, ok := user[cols[i].ID]; ok {
					want = v
				}
				want = min(max(want, cols[i].MinWidth), cols[i].MaxWidth)
				give := min(want-cols[i].MinWidth, extra)
				cols[i].MaxWidth = cols[i].MinWidth + give
				extra -= give
			}
		}
	}
	// 表头高跟主题 Spacing 走（8 倍，默认 32）：局部主题设 2.75，
	// 表头 22 与行高一致；复制当前窗口主题只改 Spacing。
	ui.Themed(func() *ui.Theme {
		c := *ui.Current().Theme()
		c.Spacing = 2.75
		return &c
	}).Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Transparent)).Children(func() {
		a.fileTableInner(cols)
	})
}

// fileTableInner 文件表本体（局部主题里表头 22、行高 22，字 12px）。
func (a *app) fileTableInner(cols []ui.TableColumn) {
	tb := ui.Table(a.fileEntries, func(e files.Entry) string { return e.Name }, cols,
		func(e files.Entry, col int) {
			switch col {
			case 0:
				name := e.Name
				if e.IsDir {
					ui.Icon(iconSized(iconFolder, 14)).Style(s.FontSize(textEmphasis), s.TextColor(cFolder))
					ui.Text(name).Style(s.FontSize(textBody),
						s.TextColor(cText), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(name)
				} else {
					ui.Icon(iconSized(iconFile, 14)).Style(s.FontSize(textBody),
						s.TextColor(fileIconColor(files.IconCategory(e.Name, e.IsDir, e.Mode))))
					ui.Text(name).Style(s.FontSize(textBody), s.TextColor(cText), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(name)
				}
			case 1:
				size := files.FormatSize(e.Size)
				if e.IsDir {
					size = "-"
				}
				ui.Text(size).Style(muted, mono, s.FontSize(textBody), s.MaxLines(1), s.Ellipsis("…"), s.TextAlign(s.End)).TooltipTruncated().Description(size)
			case 2:
				ui.Text(e.TypeName()).Style(muted, s.FontSize(textBody), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(e.TypeName())
			case 3:
				mt := e.ModTime.Format("2006/01/02 15:04")
				ui.Text(mt).Style(muted, mono, s.FontSize(textBody), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(mt)
			case 4:
				ui.Text(files.FormatMode(e.Mode)).Style(muted, mono, s.FontSize(textBody), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(files.FormatMode(e.Mode))
			case 5:
				own := fmt.Sprintf("%d/%d", e.UID, e.GID)
				ui.Text(own).Style(muted, mono, s.FontSize(textBody), s.MaxLines(1), s.Ellipsis("…")).TooltipTruncated().Description(own)
			}
		}).
		RowHeight(fileRowH).
		Columns(a.fileColLayout).
		Sort(a.fileOrder).
		Select(a.fileSel).
		OnActivate(a.openEntry).
		CellMenu(func(m *ui.Menu, e files.Entry, col int) { a.fileMenu(m, e) }).
		ScrollbarStyle(thinScrollbar).KeepScrollbars(true).
		Style(s.Grow(1), s.Width(s.Fill), s.FontSize(textBody), gutterRight(a.fileScroll, 0))
	// 选中淡蓝底（框架默认整块饱和蓝，与规范冲突）、行悬停与底分隔线。
	// 空白区右键：行上的 CellMenu 是最内层优先，空白处落到表本身这个。
	tb.Rows.TrackScroll(a.fileScroll) // 溢出判据，给滚动条让位
	tb.ContextMenu(a.fileBlankMenu)
	// F2/Delete/Ctrl+C/V 只在文件表聚焦时生效。
	tb.OnKey(a.fileKey)
	tb.Rows.SelectionColor(cSelection).SelectionTextColor(cText).
		RowStyle(s.Of(s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider),
			s.Hover(s.Background(cHover))))
	ui.Dynamic(func() {
		if len(a.fileEntries()) > 0 || !a.fileReady.Get() {
			return
		}
		if q := a.fileFilter.Get(); q != "" {
			ui.Row().Style(s.Padding(space6, space4), s.Gap(space4), s.Align(s.Center)).Children(func() {
				ui.Text("没有匹配「"+q+"」的文件").Style(s.FontSize(textBody), s.TextColor(cMuted))
				ui.Button("清除过滤").Style(btnGhost, s.Height(24), s.FontSize(textBody)).
					OnClick(func() { a.fileFilter.Set("") })
			})
		} else {
			emptyState(iconFolderOpen, "空目录", "这个目录里还没有文件。", nil)
		}
	})
}

// fileEntries 过滤+排序后的列表，带缓存：列表/过滤/排序没变不重算
// （表数据函数每帧都可能被框架叫，大目录重排是浪费）。
func (a *app) fileEntries() []files.Entry {
	list := a.fileList.Get()
	key := fmt.Sprintf("%p/%d/%s/%d", list, len(list), a.fileFilter.Get(), a.fileSort.Get())
	if key == a.fileCacheKey && len(list) == len(a.fileCacheList) &&
		(len(list) == 0 || &list[0] == &a.fileCacheList[0]) {
		return a.fileCacheResult
	}
	entries := files.FilterEntries(list, a.fileFilter.Get())
	if len(entries) > 0 {
		sorted := make([]files.Entry, len(entries))
		copy(sorted, entries)
		v := a.fileSort.Get()
		files.SortBy(sorted, files.SortKey(v/2), v%2 == 1)
		entries = sorted
	}
	a.fileCacheKey, a.fileCacheList, a.fileCacheResult = key, list, entries
	return entries
}

func (a *app) openEntry(e files.Entry) {
	t := a.active()
	if t == nil {
		return
	}
	if e.IsDir {
		a.loadDir(t, files.Join(t.fileDir, e.Name))
	} else {
		a.openEditor(t, e)
	}
}

func (a *app) selectedEntry() (*tab, files.Entry, bool) {
	t := a.active()
	if t == nil {
		return nil, files.Entry{}, false
	}
	for _, e := range t.fileEntries {
		if e.Name == a.fileSel.Peek() {
			return t, e, true
		}
	}
	return nil, files.Entry{}, false
}

// gotoPath 路径框回车跳转。
func (a *app) gotoPath() {
	t := a.active()
	if t == nil || t.files == nil {
		return
	}
	a.loadDir(t, files.Resolve(a.filePath.Peek(), t.fileDir, t.fileHome))
}

// onTermDir 终端 OSC 7 报告目录变化（reader goroutine），变化时才跟随。
// bash 不发 OSC 7，由 monitorLoop 轮询 /proc 兜底（pollShellDir）。
func (a *app) onTermDir(t *tab, dir string) {
	// reader goroutine 回调：只投递目录，状态改动回主线程。
	mygo.RunOnMain(func() {
		if dir == "" || dir == t.termDir {
			return
		}
		t.termDir = dir
		t.shellDir = dir
		if a.followCd.Peek() && dir != t.fileDir {
			a.loadDirModeMain(t, dir, navFresh)
		}
	})
}

// copyPath 复制远程路径到剪贴板。
func (a *app) copyPath(p string) {
	mygo.Clipboard.WriteText(p)
	mygo.NewNotification(mygo.NotificationOptions{Title: "已复制路径", Body: p}).Show()
}

// showFiles 把当前标签的 SFTP 状态画到面板，主线程调用。
func (a *app) showFiles() {
	t := a.active()
	switch {
	case t == nil:
		a.fileReady.Set(false)
		a.fileList.Set(nil)
		a.filePath.Set("")
		a.fileSel.Set("")
		a.fileMsg.Set("未连接")
		a.fileNotice.Set("")
	case t.exited.Peek():
		a.fileReady.Set(false)
		a.fileList.Set(nil)
		a.fileMsg.Set("已断开")
		a.fileNotice.Set("")
	default:
		a.fileReady.Set(t.files != nil)
		entries := t.fileEntries
		if !a.getSettings().ShowHiddenFiles {
			entries = nil
			for _, e := range t.fileEntries {
				if !strings.HasPrefix(e.Name, ".") {
					entries = append(entries, e)
				}
			}
		}
		a.fileList.Set(entries)
		a.filePath.Set(t.fileDir)
		a.fileSel.Set(t.fileSel)
		a.fileNotice.Set(t.fileErr)
		a.fileNoticeDetail.Set(t.fileErrDetail)
		switch {
		case t.fileLoading:
			a.fileMsg.Set("加载中…")
		case t.files == nil:
			a.fileMsg.Set("连接 SFTP…")
			a.loadDir(t, "")
		default:
			a.fileMsg.Set("")
		}
		a.fileNav.Set(a.fileNav.Peek() + 1)
		a.syncTree(t)
	}
}

// navMode 这次跳转怎么记历史：普通跳转（含跟随 cd）记新条目，
// 后退/前进成功后才移动指针，失败历史不动。
type navMode int

const (
	navPush navMode = iota
	navBack
	navForward
	navFresh // 跳过目录缓存真列（手动刷新、跟随 cd），历史按普通跳转记
)

// dirOpenError 目录打开失败的人话提示 + 原始错误。
// 按错误类型分文案，名字取路径最后一段，根目录用完整路径。
func dirOpenError(dir string, err error) (string, string) {
	name := dir
	if i := strings.LastIndex(strings.TrimSuffix(dir, "/"), "/"); i >= 0 && i+1 < len(dir) {
		name = strings.TrimSuffix(dir[i+1:], "/")
	}
	if name == "" {
		name = dir
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "permission denied"):
		return "没有权限打开 " + name, msg
	case strings.Contains(msg, "no such file"):
		return "路径不存在：" + dir, msg
	case strings.Contains(msg, "not a directory"):
		return name + " 不是目录", msg
	default:
		if dir == "" {
			return "目录打开失败，点刷新重试", msg
		}
		return "打不开 " + name + "，点刷新重试", msg
	}
}

// loadDir 后台列目录（dir 为空表示当前目录/首次 home），结果回主线程。
func (a *app) loadDir(t *tab, dir string) { a.loadDirMode(t, dir, navPush) }

// loadDirMode 后台可调用：入口先回主线程读标签字段、处理缓存命中，
// 列目录本身在后台跑，结果再回主线程。dir 为空表示当前目录（首次为 home）。
func (a *app) loadDirMode(t *tab, dir string, mode navMode) {
	if t.sess == nil || t.exited.Peek() {
		return
	}
	mygo.RunOnMain(func() { a.loadDirModeMain(t, dir, mode) })
}

func (a *app) loadDirModeMain(t *tab, dir string, mode navMode) {
	if t.sess == nil || t.exited.Peek() {
		return
	}
	if dir == "" {
		dir = t.fileDir
	}
	seq := t.fileSeq.Add(1)
	// 同目录重列（增删改/上传后）也真列，不吃缓存。
	fresh := mode == navFresh || (dir != "" && dir == t.fileDir)
	if !fresh && dir != "" && t.files != nil {
		if entries, ok := t.files.Cached(dir); ok {
			// 缓存命中秒开，不闪加载态。
			a.applyLoadDir(t, dir, entries, nil, mode, seq)
			return
		}
	}
	go func() {
		defer recoverPanic("SFTP")
		mygo.RunOnMain(func() {
			t.fileLoading = true
			if a.active() == t {
				a.fileMsg.Set("加载中…")
			}
		})
		err := a.ensureFiles(t)
		var entries []files.Entry
		if err == nil {
			if dir == "" {
				dir = t.fileDir
			}
			if dir == "" {
				dir = t.fileHome
			}
			fc := t.filesClient()
			entries, err = listWithTimeout(t, fc, dir, fresh)
		}
		mygo.RunOnMain(func() { a.applyLoadDir(t, dir, entries, err, mode, seq) })
	}()
}

// applyLoadDir 把列目录结果落到标签上，主线程调用。
func (a *app) applyLoadDir(t *tab, dir string, entries []files.Entry, err error, mode navMode, seq int64) {
	if t.fileSeq.Load() != seq {
		return // 已有更新的跳转，这次结果作废
	}
	t.fileLoading = false
	if err != nil {
		// 失败不清空当前列表、不跳走，只出提示条。
		t.fileErr, t.fileErrDetail = dirOpenError(dir, err)
	} else {
		t.fileErr, t.fileErrDetail = "", ""
		if dir != t.fileDir && a.active() == t {
			a.fileFilter.Set("")
		}
		if t.tree != nil {
			// 同一次结果喂目录树该层，不再单独列一遍。
			var names []string
			for _, e := range entries {
				if e.IsDir {
					names = append(names, e.Name)
				}
			}
			t.tree.SetChildren(dir, names)
		}
		t.fileDir = dir
		t.fileEntries = entries
		t.fileSel = ""
		switch mode {
		case navBack:
			t.fileHist.Back()
		case navForward:
			t.fileHist.Forward()
		default:
			t.fileHist.Push(dir)
		}
	}
	if a.active() == t {
		a.showFiles()
	} else if err == nil {
		a.syncTree(t)
	}
}

// listWithTimeout 列目录带 30 秒超时：服务器假死不无限挂起，
// 超时关掉该标签 SFTP 客户端，下次操作自动重建（审核 7）。
func listWithTimeout(t *tab, fc *files.Client, dir string, fresh bool) ([]files.Entry, error) {
	if fc == nil {
		return nil, fmt.Errorf("连接已断开")
	}
	type result struct {
		entries []files.Entry
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		var entries []files.Entry
		var err error
		if fresh {
			entries, err = fc.ListFresh(dir)
		} else {
			entries, err = fc.List(dir)
		}
		ch <- result{entries, err}
	}()
	select {
	case r := <-ch:
		return r.entries, r.err
	case <-time.After(30 * time.Second):
		t.closeFiles()
		return nil, fmt.Errorf("列目录超时（30 秒），已重置文件连接，请重试")
	}
}

// filesClient 取当前 SFTP 客户端（可能为 nil），并发安全。
func (t *tab) filesClient() *files.Client {
	t.filesMu.Lock()
	defer t.filesMu.Unlock()
	return t.files
}

// closeFiles 关闭并清掉 SFTP 客户端（断开/重连时），并发安全。
func (t *tab) closeFiles() {
	t.filesMu.Lock()
	defer t.filesMu.Unlock()
	if t.files != nil {
		t.files.Close()
		t.files = nil
	}
}

// ensureFiles 懒创建标签的 SFTP 客户端，后台调用。
// 持锁创建：文件表与目录树同时首次加载只建一个（审核 6）。
func (a *app) ensureFiles(t *tab) error {
	t.filesMu.Lock()
	defer t.filesMu.Unlock()
	if t.files != nil {
		return nil
	}
	c, err := files.New(t.sess.SSHClient())
	if err != nil {
		return err
	}
	home, err := c.Home()
	if err != nil {
		home = "/"
	}
	t.files, t.fileHome = c, home
	if t.fileDir == "" {
		if t.termDir != "" {
			t.fileDir = t.termDir
		} else {
			t.fileDir = home
		}
	}
	return nil
}

// progress 更新传输记录（进度在传输页看），节流刷新。
func (a *app) progress(t *tab, name string, id int64) files.Progress {
	last := time.Time{}
	return func(done, total int64) {
		if time.Since(last) < 200*time.Millisecond && done < total {
			return
		}
		last = time.Now()
		a.transfers.Progress(id, done, total)
		a.refreshTransfers()
	}
}

// confirm 后台弹窗确认，默认取消。
func (a *app) confirm(title, msg, ok string) bool {
	return a.alertsMain.ask(&alertReq{kind: alertConfirm, title: title, body: msg,
		buttons: []alertButton{{label: "取消"}, {label: ok, danger: true}}}) == 1
}

// uploadFiles 选本地文件（可多选）传到当前远程目录，进并行队列。
func (a *app) uploadFiles() {
	if t := a.active(); t != nil {
		a.uploadFilesTo(t.fileDir)
	}
}

// uploadFilesTo 选本地文件传到指定远程目录（目录树右键用）。
func (a *app) uploadFilesTo(dir string) {
	t := a.active()
	if t == nil || t.files == nil {
		return
	}
	go func() {
		defer recoverPanic("上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要上传的文件", Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.uploadPaths(t, dir, paths)
	}()
}

// uploadDir 选本地文件夹整个传到当前远程目录，进并行队列。
func (a *app) uploadDir() {
	if t := a.active(); t != nil {
		a.uploadDirTo(t.fileDir)
	}
}

// uploadDirTo 选本地文件夹传到指定远程目录（目录树右键用）。
func (a *app) uploadDirTo(dir string) {
	t := a.active()
	if t == nil || t.files == nil {
		return
	}
	go func() {
		defer recoverPanic("上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要上传的文件夹", Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.uploadPaths(t, dir, paths)
	}()
}

type uploadJob struct {
	local, remote, name string
	isDir               bool
	size                int64
}

// dupUploadIndex 同批里已排了相同远程目标的下标，没有为 -1。
func dupUploadIndex(jobs []uploadJob, remote string) int {
	for i, j := range jobs {
		if j.remote == remote {
			return i
		}
	}
	return -1
}

// uploadPaths 上传一批本地文件/文件夹到远程目录（按钮选与拖拽共用）。
// 先逐个确认覆盖，同批重名目标让用户选留哪份，再全部进并行队列；
// 都传完刷新一次列表。后台调用。
func (a *app) uploadPaths(t *tab, dir string, paths []string) {
	var jobs []uploadJob
	for _, local := range paths {
		info, err := os.Stat(local)
		if err != nil {
			errorDialogRaw("读不到本地文件", local+" 读不到。", err.Error())
			continue
		}
		name := filepath.Base(local)
		remote := files.Join(dir, name)
		j := uploadJob{local: local, remote: remote, name: name, isDir: info.IsDir()}
		if !j.isDir {
			j.size = info.Size()
		}
		if dup := dupUploadIndex(jobs, remote); dup >= 0 {
			if a.confirm("同批有重名文件",
				name+" 在这一批里有两份，传到同一位置。用后一份覆盖先一份？取消则跳过后一份。",
				"覆盖") {
				jobs[dup] = j
			}
			continue
		}
		exists, exErr := t.files.ExistsErr(remote)
		if exErr != nil {
			errorDialogRaw("检查远程文件失败", remote+" 是否存在没查清，为防误覆盖已跳过。", exErr.Error())
			continue
		}
		if exists {
			kind := "文件"
			if info.IsDir() {
				kind = "文件夹"
			}
			if !a.confirm("覆盖远程"+kind+"？",
				remote+" 已存在，同名文件会被覆盖，继续？", "覆盖") {
				continue
			}
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return
	}
	var left atomic.Int64
	left.Store(int64(len(jobs)))
	fc := t.filesClient() // 入队时捕获，排队期间断开不解引用已置 nil 的 t.files
	if fc == nil {
		return
	}
	for _, j := range jobs {
		j := j
		a.queueTransfer(transfers.Upload, j.name, j.local, j.remote, j.size,
			func(ctx context.Context, id int64) error {
				if j.isDir {
					return fc.UploadDirCtx(ctx, j.local, dir, a.dirProgress(t, "上传", id), a.transferNote(id))
				}
				return fc.UploadCtx(ctx, j.local, j.remote, a.progress(t, "上传 "+j.name, id), a.transferNote(id))
			},
			func(err error) {
				if err != nil && !isCancelErr(err) {
					errorDialogRaw("上传失败 "+j.name, errHuman, err.Error())
				}
				if left.Add(-1) == 0 {
					a.loadDir(t, dir)
				}
			})
	}
}

// downloadEntry 下载当前目录的选中项，进并行队列。
func (a *app) downloadEntry(t *tab, e files.Entry) {
	a.downloadRemote(t, files.Join(t.fileDir, e.Name), e.Name, e.IsDir, e.Size)
}

// downloadRemote 下载远程文件或整个文件夹，进并行队列。
// 落到设置里的下载目录；目录留空时每次弹窗选。
func (a *app) downloadRemote(t *tab, remote, name string, isDir bool, size int64) {
	if t.files == nil {
		return
	}
	e := files.Entry{Name: name, IsDir: isDir, Size: size}
	go func() {
		defer recoverPanic("下载")
		done := func(err error) {
			if err != nil && !isCancelErr(err) {
				errorDialogRaw("下载失败 "+e.Name, errHuman, err.Error())
			}
		}
		fc := t.filesClient()
		if fc == nil {
			return
		}
		if e.IsDir {
			bases := []string{a.getSettings().DownloadDir}
			if bases[0] == "" {
				var err error
				bases, err = mygo.Dialog.Open(mygo.OpenDialogOptions{
					Parent: a.win, Title: "下载文件夹到", Directory: true,
				})
				if err != nil || len(bases) == 0 {
					return
				}
			}
			_ = os.MkdirAll(bases[0], 0o755)
			target := files.LocalJoin(bases[0], e.Name)
			if _, err := os.Stat(target); err == nil &&
				!a.confirm("覆盖本地文件夹？", target+" 已存在，同名文件会被覆盖，继续？", "覆盖") {
				return
			}
			base := bases[0]
			a.queueTransfer(transfers.Download, e.Name, target, remote, 0,
				func(ctx context.Context, id int64) error {
					return fc.DownloadDirCtx(ctx, remote, base, a.dirProgress(t, "下载", id), a.transferNote(id))
				}, done)
		} else {
			local := ""
			if dd := a.getSettings().DownloadDir; dd != "" {
				_ = os.MkdirAll(dd, 0o755)
				local = files.LocalJoin(dd, e.Name)
			} else {
				var err error
				local, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
					Parent: a.win, Title: "保存到", DefaultPath: files.SafeLocalName(e.Name),
				})
				if err != nil || local == "" {
					return
				}
			}
			if _, err := os.Stat(local); err == nil &&
				!a.confirm("覆盖本地文件？", local+" 已存在，覆盖它？", "覆盖") {
				return
			}
			a.queueTransfer(transfers.Download, e.Name, local, remote, e.Size,
				func(ctx context.Context, id int64) error {
					return fc.DownloadCtx(ctx, remote, local, a.progress(t, "下载 "+e.Name, id), a.transferNote(id))
				}, done)
		}
	}()
}

// dirProgress 递归传输进度更新传输记录，节流刷新。
func (a *app) dirProgress(t *tab, verb string, id int64) files.DirProgress {
	last := time.Time{}
	return func(name string, done, total int64) {
		if time.Since(last) < 200*time.Millisecond && done < total {
			return
		}
		last = time.Now()
		a.transfers.Progress(id, done, total)
		a.refreshTransfers()
	}
}

// openNameIn 打开新建/重命名输入框，dir 为操作所在目录（目录树右键
// 传树节点目录，文件菜单传当前目录）。
func (a *app) openNameIn(mode, target, dir string) {
	a.nameMode, a.nameTarget, a.nameDir = mode, target, dir
	if mode == "rename" {
		a.nameInput.Set(target)
	} else {
		a.nameInput.Set("")
	}
	a.nameOpen.Set(true)
}

func (a *app) nameDialog() {
	ui.Dialog(a.nameOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgS))
		ui.Text(func() string {
			switch a.nameMode {
			case "rename":
				return "重命名"
			case "newfile":
				return "新建文件"
			default:
				return "新建文件夹"
			}
		}).Style(dlgTitle)
		dlgField("名称", func() {
			ui.TextInput(a.nameInput).Placeholder("名称").OnSubmit(a.submitName).Label("名称").
				Style(inputStyle, s.Width(s.Fill), s.MinWidth(0))
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.nameOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.submitName)
		})
	})
}

func (a *app) submitName() {
	name := strings.TrimSpace(a.nameInput.Peek())
	t := a.active()
	if t == nil || t.files == nil || name == "" || strings.Contains(name, "/") {
		if name != "" && strings.Contains(name, "/") {
			errorDialog("名称不合法", "名称里不能有 /，换个名字。")
		}
		return
	}
	a.nameOpen.Set(false)
	mode, target, dir := a.nameMode, a.nameTarget, a.nameDir
	if dir == "" {
		dir = t.fileDir
	}
	go func() {
		defer recoverPanic("SFTP")
		var err error
		switch mode {
		case "rename":
			err = t.files.Rename(files.Join(dir, target), files.Join(dir, name))
		case "newfile":
			if t.files.Exists(files.Join(dir, name)) {
				errorDialog("已存在", name+" 已存在，换个名字。")
				return
			}
			err = t.files.CreateFile(files.Join(dir, name))
		default:
			err = t.files.Mkdir(files.Join(dir, name))
		}
		if err != nil {
			errorDialogRaw("操作失败", errHuman, err.Error())
		}
		mygo.RunOnMain(func() {
			if t.tree != nil {
				t.tree.Invalidate(dir)
				a.loadTreeChildren(t, dir)
			}
		})
		a.loadDirMode(t, "", navFresh)
	}()
}

func (a *app) deleteFileDialog() {
	ui.Dialog(a.delFileOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM))
		ui.Text(func() string { return "删除 " + a.delTarget.Name + "？" }).Style(dlgTitle)
		ui.Text(func() string {
			if a.delTarget.IsDir {
				return "目录 " + a.delTarget.Name + " 会连同里面所有内容一起删掉，删了找不回来。"
			}
			return "文件 " + a.delTarget.Name + " 删了找不回来。"
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.delFileOpen.Set(false) })
			ui.Button("删除").Style(dlgBtnDanger).OnClick(func() {
				a.delFileOpen.Set(false)
				t := a.active()
				if t == nil || t.files == nil {
					return
				}
				target, dir := a.delTarget, a.delDir
				if dir == "" {
					dir = t.fileDir
				}
				removed := files.Join(dir, target.Name)
				go func() {
					defer recoverPanic("删除")
					if err := t.files.RemoveAll(removed); err != nil {
						errorDialogRaw("删除失败 "+target.Name, errHuman, err.Error())
					}
					mygo.RunOnMain(func() { a.afterRemove(t, removed) })
				}()
			})
		})
	})
}

// chmodBitValues 弹窗 9 个勾选对应的权限位 rwxrwxrwx。
var chmodBitValues = [9]uint32{
	0o400, 0o200, 0o100, 0o040, 0o020, 0o010, 0o004, 0o002, 0o001,
}

// chmodPerm 勾选的 rwx 位 + 目标原有特殊位（setuid/setgid/sticky
// 弹窗不显示，保存时保留不清除）。
func (a *app) chmodPerm() uint32 {
	p := files.PermBits(a.chmodTarget.Mode) & 0o7000
	for i, v := range chmodBitValues {
		if a.chmodBits[i].Get() {
			p |= v
		}
	}
	return p
}

func (a *app) setChmodBits(p uint32) {
	for i, v := range chmodBitValues {
		a.chmodBits[i].Set(p&v != 0)
	}
}

// openChmodIn 打开修改权限弹窗，勾选按当前权限初始化；
// 文件夹后台统计递归项数供确认提示。dir 为目标所在目录。
func (a *app) openChmodIn(e files.Entry, dir string) {
	a.chmodTarget, a.chmodDir = e, dir
	a.setChmodBits(files.PermBits(e.Mode))
	a.chmodCount.Set(-1)
	a.chmodOpen.Set(true)
	t := a.active()
	if e.IsDir && t != nil && t.files != nil {
		name := e.Name
		go func() {
			defer recoverPanic("修改权限")
			n, err := t.files.CountRecursive(files.Join(dir, name))
			mygo.RunOnMain(func() {
				if err == nil && a.chmodTarget.Name == name {
					a.chmodCount.Set(n)
				}
			})
		}()
	}
}

func (a *app) chmodDialog() {
	ui.Dialog(a.chmodOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM))
		ui.Text("修改文件权限").Style(dlgTitle)
		ui.Text(func() string { return a.chmodTarget.Name }).
			Style(bodyText, s.MaxLines(1))
		rows := []struct {
			label string
			base  int
		}{{"所有者", 0}, {"组", 3}, {"其他", 6}}
		for _, r := range rows {
			r := r
			ui.Column().Style(s.Gap(space2)).Children(func() {
				ui.Text(r.label).Style(s.FontSize(textBody),
					s.TextColor(cText), s.Background(cPanel),
					s.Padding(0, space2), s.NoShrink(true))
				ui.Row().Style(s.Gap(space5), s.Align(s.Center), s.Justify(s.SpaceBetween),
					s.Padding(12, 14), s.BorderWidth(1),
					s.BorderColor(cBorder), s.Radius(radiusControl)).Children(func() {
					ui.Checkbox(a.chmodBits[r.base], "读取").Label(r.label + "读取")
					ui.Checkbox(a.chmodBits[r.base+1], "写入").Label(r.label + "写入")
					ui.Checkbox(a.chmodBits[r.base+2], "执行").Label(r.label + "执行")
				})
			})
		}
		// 文件夹默认递归应用到子项，不设勾选；弹窗不写说明，应用时弹确认报项数。
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.chmodOpen.Set(false) })
			ui.PrimaryButton("应用权限").Style(dlgBtnPrimary).OnClick(a.submitChmod)
		})
	})
	alertDialog(a.chmodConfirm, "递归修改权限？",
		func() string {
			if n := a.chmodCount.Get(); n >= 0 {
				return a.chmodTarget.Name + " 及全部子项共 " + fmt.Sprint(n) +
					" 项的权限都会改成所选权限，确认？"
			}
			return a.chmodTarget.Name + " 及全部子项的权限都会改成所选权限，确认？"
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "递归修改", Destructive: true, OnClick: a.doChmod})
}

func (a *app) submitChmod() {
	if a.chmodTarget.IsDir {
		a.chmodConfirm.Set(true)
		return
	}
	a.doChmod()
}

func (a *app) doChmod() {
	a.chmodOpen.Set(false)
	t := a.active()
	if t == nil || t.files == nil {
		return
	}
	target, dir := a.chmodTarget, a.chmodDir
	if dir == "" {
		dir = t.fileDir
	}
	perm := a.chmodPerm()
	recursive := target.IsDir
	go func() {
		defer recoverPanic("修改权限")
		var err error
		if recursive {
			_, err = t.files.ChmodRecursive(files.Join(dir, target.Name), perm)
		} else {
			err = t.files.Chmod(files.Join(dir, target.Name), perm)
		}
		if err != nil {
			errorDialogRaw("修改权限失败 "+target.Name, errHuman, err.Error())
		}
		a.loadDirMode(t, "", navFresh)
	}()
}
