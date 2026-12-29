// SFTP 文件面板：每标签一个客户端跑在同一条 SSH 连接上。
// 网络操作都在后台 goroutine，界面更新一律回主线程。
package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 工具栏图标见 icons_lucide.go（Lucide 子集）。

// iconBtn 紧凑图标按钮，tooltip 说明用途。
func (a *app) iconBtn(icon *ui.SVG, tip string, enabled func() bool, onClick func()) {
	a.iconBtnSized(icon, tip, 15, enabled, onClick, nil)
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
		ui.TextInput(a.filePath).Placeholder("远程路径").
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
						return strings.Contains(msg, "加载中") || strings.Contains(msg, "连接 SFTP") || strings.Contains(msg, "重新连接")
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
	if t == nil || t.filesClient() == nil || t.fileLoading {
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
	// 选中同步回标签，换标签回来还在。断开时 showFiles 清的是
	// 界面选中，标签里保留的选中不跟着清（重连回来还在）。
	ui.Effect(func() {
		name := a.fileSel.Get()
		if t := a.active(); t != nil && !t.exited.Peek() {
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
		if len(a.fileEntries()) > 0 || !a.fileReady.Get() || a.fileViewKey != "" {
			return
		}
		if q := a.fileFilter.Get(); q != "" {
			ui.Row().Style(s.Padding(space6, space4), s.Gap(space4), s.Align(s.Center)).Children(func() {
				ui.Text("没有匹配「"+q+"」的文件").Style(s.FontSize(textBody), s.TextColor(cMuted))
				ui.Button("清除过滤").Style(btnGhost, s.Height(24), s.FontSize(textBody)).
					OnClick(func() { a.fileFilter.Set("") })
			})
		} else {
			emptyState(iconFolderOpen, "空目录", "", nil)
		}
	})
}

// fileViewSyncMax 不超过这个条目数同步过滤/排序，超过走防抖+后台。
const fileViewSyncMax = 2000

func computeFileView(list []files.Entry, query string, sortV int) []files.Entry {
	entries := files.FilterEntries(list, query)
	if len(entries) > 0 {
		sorted := make([]files.Entry, len(entries))
		copy(sorted, entries)
		files.SortBy(sorted, files.SortKey(sortV/2), sortV%2 == 1)
		entries = sorted
	}
	return entries
}

// fileEntries 过滤+排序后的列表，带缓存：列表/过滤/排序没变不重算。
// 大目录搜索输入防抖后后台算，期间同列表先给旧结果、新列表先给空，
// 序号作废过期结果，不在主线程逐键全量过滤排序。
func (a *app) fileEntries() []files.Entry {
	if a.fileViewVer != nil {
		a.fileViewVer.Get()
	}
	list := a.fileList.Get()
	query, sortV := a.fileFilter.Get(), a.fileSort.Get()
	key := fmt.Sprintf("%p/%d/%s/%d", list, len(list), query, sortV)
	sameList := len(list) == len(a.fileCacheList) &&
		(len(list) == 0 || &list[0] == &a.fileCacheList[0])
	if key == a.fileCacheKey && sameList {
		return a.fileCacheResult
	}
	if len(list) <= fileViewSyncMax {
		a.fileViewSeq++
		a.fileViewKey = ""
		if a.fileViewTimer != nil {
			a.fileViewTimer.Stop()
		}
		entries := computeFileView(list, query, sortV)
		a.fileCacheKey, a.fileCacheList, a.fileCacheResult = key, list, entries
		return entries
	}
	if a.fileViewKey != key {
		a.fileViewSeq++
		seq := a.fileViewSeq
		a.fileViewKey = key
		if a.fileViewTimer != nil {
			a.fileViewTimer.Stop()
		}
		onMain := runOnMain
		a.fileViewTimer = time.AfterFunc(120*time.Millisecond, func() {
			entries := computeFileView(list, query, sortV)
			onMain(func() {
				if a.fileViewSeq != seq {
					return
				}
				a.fileViewKey = ""
				a.fileCacheKey, a.fileCacheList, a.fileCacheResult = key, list, entries
				if a.fileViewVer != nil {
					a.fileViewVer.Set(a.fileViewVer.Peek() + 1)
				}
			})
		})
	}
	if sameList {
		return a.fileCacheResult
	}
	return nil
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
	if t == nil || t.filesClient() == nil {
		return
	}
	a.loadDir(t, files.Resolve(a.filePath.Peek(), t.fileDir, t.fileHome))
}

// onTermDir 终端 OSC 7 报告目录变化（reader goroutine），变化时才跟随。
// bash 不发 OSC 7，由 monitorLoop 合并采样轮询 /proc 兜底。
func (a *app) onTermDir(t *tab, snap sessSnap, dir string) {
	// reader goroutine 回调：只投递目录，状态改动回主线程。
	a.onMainIfCurrent(t, snap, func() {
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
		a.fileNoticeDetail.Set("")
	case t.exited.Peek():
		a.fileReady.Set(false)
		a.fileList.Set(nil)
		a.filePath.Set("")
		a.fileSel.Set("")
		a.fileNoticeDetail.Set("")
		if t.reconnectingNow() {
			a.fileMsg.Set("正在重新连接…")
		} else {
			a.fileMsg.Set("已断开")
		}
		a.fileNotice.Set("")
	default:
		fc := t.filesClient()
		a.fileReady.Set(fc != nil)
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
		case fc == nil && t.fileErr != "":
			// SFTP 建不起来：显示错误等用户重试，不自动反复建连接。
			a.fileMsg.Set(t.fileErr)
		case fc == nil:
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
	if t.snapshot().sess == nil {
		return // exited 是 Signal，只在主线程闭包里判（loadDirModeMain）
	}
	runOnMain(func() { a.loadDirModeMain(t, dir, mode) })
}

func (a *app) loadDirModeMain(t *tab, dir string, mode navMode) {
	if t.snapshot().sess == nil || t.exited.Peek() {
		return
	}
	if dir == "" {
		dir = t.fileDir
	}
	seq := t.fileSeq.Add(1)
	snap0 := t.snapshot()
	// 同目录重列（增删改/上传后）也真列，不吃缓存。
	fresh := mode == navFresh || (dir != "" && dir == t.fileDir)
	if fc := t.filesClientFor(snap0); !fresh && dir != "" && fc != nil {
		if entries, ok := fc.Cached(dir); ok {
			// 缓存命中秒开，不闪加载态。
			a.applyLoadDir(t, dir, t.fileHome, entries, nil, mode, seq)
			return
		}
	}
	snap, termDir, home := t.snapshot(), t.termDir, t.fileHome
	go func() {
		defer recoverPanic("SFTP")
		// panic 也清掉自己的加载态，不让 fileLoading 永真。
		defer panicCleanup(func() {
			a.onMainIfCurrent(t, snap, func() {
				if t.fileLoadingSeq == seq {
					t.fileLoading = false
					if a.active() == t {
						a.showFiles()
					}
				}
			})
		})
		a.onMainIfCurrent(t, snap, func() {
			if t.fileSeq.Load() == seq {
				t.fileLoading = true
				t.fileLoadingSeq = seq
				if a.active() == t {
					a.fileMsg.Set("加载中…")
				}
			}
		})
		fc, newHome, err := a.ensureFiles(t, snap)
		if newHome != "" {
			home = newHome
		}
		var entries []files.Entry
		if err == nil {
			dir = resolveLoadDir(dir, termDir, home)
			entries, err = listWithTimeoutSeq(t, fc, dir, fresh, seq)
		}
		a.onMainIfCurrent(t, snap, func() { a.applyLoadDir(t, dir, home, entries, err, mode, seq) })
	}()
}

// resolveLoadDir 定首次列目录：显式目录 > 终端目录 > home > 根目录。
func resolveLoadDir(dir, termDir, home string) string {
	for _, d := range []string{dir, termDir, home} {
		if d != "" {
			return d
		}
	}
	return "/"
}

// applyLoadDir 把列目录结果落到标签上，主线程调用。
func (a *app) applyLoadDir(t *tab, dir, home string, entries []files.Entry, err error, mode navMode, seq int64) {
	if t.fileSeq.Load() != seq {
		// 结果作废，但自己的加载态要清（列目录超时毒化会递增 fileSeq，
		// 不清就一直转圈）；更新一轮的加载态不碰。
		if t.fileLoadingSeq == seq {
			t.fileLoading = false
			if a.active() == t {
				a.showFiles()
			}
		}
		return
	}
	t.fileLoading = false
	if home != "" {
		t.fileHome = home
	}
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
		t.fileSel = preserveSel(t.fileDir, dir, t.fileSel, entries)
		t.fileDir = dir
		t.fileEntries = entries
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

// preserveSel 同目录刷新保留选中（条目还在才留），换目录清选中。
func preserveSel(oldDir, dir, sel string, entries []files.Entry) string {
	if sel == "" || oldDir != dir {
		return ""
	}
	for _, e := range entries {
		if e.Name == sel {
			return sel
		}
	}
	return ""
}

// listTimeout 列目录超时上限，单测可调小。
var listTimeout = 30 * time.Second

// listWithTimeout 列目录带超时：服务器假死不无限挂起。
// 超时毒化该客户端：摘下让新操作重建，在途传输用完才真关，
// 不误伤共用同一客户端的传输/编辑器保存。
func listWithTimeout(t *tab, fc *files.Client, dir string, fresh bool) ([]files.Entry, error) {
	return listWithTimeoutSeq(t, fc, dir, fresh, 0)
}

// listWithTimeoutSeq 同 listWithTimeout，seq>0 时只有仍是当前导航
// 意图才毒化客户端，已被新导航取代的慢请求超时不误杀健康客户端。
func listWithTimeoutSeq(t *tab, fc *files.Client, dir string, fresh bool, seq int64) ([]files.Entry, error) {
	if fc == nil {
		return nil, fmt.Errorf("连接已断开")
	}
	entries, err := runWithInterrupt(context.Background(), listTimeout, nil,
		func() bool {
			if seq == 0 {
				// 目录树列层超时：毒化客户端但不递增 fileSeq，
				// 不作废在途的导航列目录。
				return t.interruptFilesKeepSeq(fc)
			}
			if t.fileSeq.Load() == seq {
				return t.interruptFiles(fc)
			}
			return false // 已被新导航取代的慢请求超时不误杀健康客户端
		},
		func() ([]files.Entry, error) {
			if fresh {
				return fc.ListFresh(dir)
			}
			return fc.List(dir)
		})
	if err != nil && isRemoteOpTimeout(err) {
		return nil, fmt.Errorf("列目录超时（%s），已重置文件连接，请重试", listTimeout)
	}
	return entries, err
}

// filesClient 取当前 SFTP 客户端（可能为 nil），并发安全。
// 毒化客户端已摘下，不会从这里拿到。
func (t *tab) filesClient() *files.Client {
	t.filesMu.Lock()
	defer t.filesMu.Unlock()
	if t.filesPoisoned[t.files] {
		return nil
	}
	return t.files
}

// filesClientFor 取与快照同代数的客户端，代数对不上返回 nil。
func (t *tab) filesClientFor(snap sessSnap) *files.Client {
	t.filesMu.Lock()
	defer t.filesMu.Unlock()
	if t.filesGen != snap.gen || t.filesPoisoned[t.files] {
		return nil
	}
	return t.files
}

// filesClientForAcquire 取客户端并在同一把锁内登记使用，
// 毒化不会发生在取与登记之间把刚取到的客户端关掉。
func (t *tab) filesClientForAcquire(snap sessSnap) (*files.Client, func()) {
	t.filesMu.Lock()
	defer t.filesMu.Unlock()
	if t.filesGen != snap.gen || t.filesPoisoned[t.files] || t.files == nil {
		return nil, func() {}
	}
	fc := t.files
	if t.filesUse == nil {
		t.filesUse = map[*files.Client]int{}
	}
	t.filesUse[fc]++
	return fc, t.releaseFilesUse(fc)
}

func (t *tab) releaseFilesUse(fc *files.Client) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			t.filesMu.Lock()
			t.filesUse[fc]--
			last := t.filesUse[fc] <= 0
			if last {
				delete(t.filesUse, fc)
			}
			closeIt := last && t.filesPoisoned[fc]
			if closeIt {
				delete(t.filesPoisoned, fc)
			}
			t.filesMu.Unlock()
			if closeIt {
				fc.Close()
			}
		})
	}
}

// acquireFilesUse 登记在途使用（传输/编辑器保存/一次性文件操作），
// 返回释放函数。毒化客户端等计数归零才真关。
func (t *tab) acquireFilesUse(fc *files.Client) func() {
	if fc == nil {
		return func() {}
	}
	t.filesMu.Lock()
	if t.filesUse == nil {
		t.filesUse = map[*files.Client]int{}
	}
	t.filesUse[fc]++
	t.filesMu.Unlock()
	return t.releaseFilesUse(fc)
}

// poisonFiles 列目录超时毒化客户端：从标签摘下（新操作走 ensureFiles
// 重建），递增 fileSeq 作废在途列目录；无在途使用立即关，
// 有传输在跑等它自己结束释放后关，不误伤。
func (t *tab) poisonFiles(fc *files.Client) { t.poisonFilesMode(fc, true) }

func (t *tab) poisonFilesMode(fc *files.Client, invalidate bool) {
	t.poisonFilesModeRet(fc, invalidate)
}

// interruptFiles 操作超时打断：毒化摘下客户端，没人登记使用就
// 立即关通道打断阻塞请求回收 goroutine；还有传输/编辑器等登记
// 使用时只标记毒化，等它们释放时关（独占通道不受影响），
// 不误伤在途工作。返回是否已毒化（fc 为空为假）。
func (t *tab) interruptFiles(fc *files.Client) bool {
	return t.poisonFilesModeRet(fc, true)
}

// interruptFilesKeepSeq 同 interruptFiles，但不递增 fileSeq（目录树超时用）。
func (t *tab) interruptFilesKeepSeq(fc *files.Client) bool {
	return t.poisonFilesModeRet(fc, false)
}

// poisonFilesModeRet 毒化核心，返回是否已毒化。无登记使用立即
// 关通道；有登记使用只标记，等最后释放时关。
func (t *tab) poisonFilesModeRet(fc *files.Client, invalidate bool) bool {
	if fc == nil {
		return false
	}
	t.filesMu.Lock()
	current := t.files == fc
	if current {
		t.files, t.filesGen = nil, 0
	}
	if t.filesUse[fc] > 0 {
		if t.filesPoisoned == nil {
			t.filesPoisoned = map[*files.Client]bool{}
		}
		t.filesPoisoned[fc] = true
		t.filesMu.Unlock()
		if current && invalidate {
			t.fileSeq.Add(1) // 只作废当前会话在途列目录，不误伤新会话
		}
		return true
	}
	delete(t.filesPoisoned, fc)
	t.filesMu.Unlock()
	if current && invalidate {
		t.fileSeq.Add(1)
	}
	fc.Close()
	return true
}

// closeFiles 关闭并清掉 SFTP 客户端（断开/重连时），并发安全。
// 同时作废在途的列目录结果，旧会话数据不回写新会话。
func (t *tab) closeFiles() {
	t.fileSeq.Add(1)
	t.filesMu.Lock()
	fc, poisoned := t.files, t.filesPoisoned
	t.files, t.filesGen, t.filesPoisoned = nil, 0, nil
	t.filesMu.Unlock()
	if fc != nil {
		fc.Close()
	}
	for p := range poisoned {
		if p != fc {
			p.Close()
		}
	}
}

// closeFilesIf 只关指定的那个客户端（不误关重连后的新客户端），
// 同时递增 fileSeq 作废在途列目录结果。
func (t *tab) closeFilesIf(fc *files.Client) {
	if fc == nil {
		return
	}
	t.filesMu.Lock()
	hit := t.files == fc || t.filesPoisoned[fc]
	if t.files == fc {
		t.files, t.filesGen = nil, 0
	}
	delete(t.filesPoisoned, fc)
	t.filesMu.Unlock()
	if hit {
		t.fileSeq.Add(1)
		fc.Close()
	}
}

// filesBuildCall 一次 SFTP 客户端构建任务：同标签同代数只跑一个，
// 并发调用者加入等待。构建超时后登记保留到构建真退出，重复触发
// 不积累 goroutine；迟到完成只清自己的登记，不碰新一轮。
type filesBuildCall struct {
	gen  int64
	done chan struct{}
	fc   *files.Client
	home string
	err  error
}

// ensureFilesTimeout 建 SFTP 客户端与等待上限，与列目录超时一致。
var ensureFilesTimeout = 30 * time.Second

// buildFilesClient 真正建客户端，单测可注入假构建器。
var buildFilesClient = func(snap sessSnap) (*files.Client, string, error) {
	fc, home, err := files.NewTimeout(snap.sess.SSHClient(), ensureFilesTimeout)
	if err == nil && fc != nil {
		fc.SetIdentity(snap.sess.Identity()) // 续传 meta 绑这台服务器+用户
	}
	return fc, home, err
}

// ensureFiles 懒创建标签的 SFTP 客户端，后台调用。snap 由调用方
// 捕获传入。锁外构建、锁内安装，安装时查标签未关、代数未变、
// 无同代数已装客户端；不满足就关掉新建的。已有客户端时 home 为空。
func (a *app) ensureFiles(t *tab, snap sessSnap) (*files.Client, string, error) {
	return a.ensureFilesCtx(context.Background(), t, snap)
}

// ensureFilesCtx 同 ensureFiles，等待构建可被 ctx 取消（传输取消
// 不再等满构建超时占槽）；构建登记保留，后续调用加入同一次构建。
func (a *app) ensureFilesCtx(ctx context.Context, t *tab, snap sessSnap) (*files.Client, string, error) {
	if snap.sess == nil || snap.closed {
		return nil, "", fmt.Errorf("连接已断开")
	}
	t.filesMu.Lock()
	if cur := t.snapshot(); cur.closed || cur.gen != snap.gen {
		t.filesMu.Unlock()
		return nil, "", fmt.Errorf("连接已断开") // 旧代数迟到，不碰新客户端与登记
	}
	if t.files != nil && t.filesGen == snap.gen && !t.filesPoisoned[t.files] {
		fc := t.files
		t.filesMu.Unlock()
		return fc, "", nil
	}
	var stale *files.Client
	if t.files != nil { // 旧代数残留客户端，不返回也不留着；锁外关
		stale = t.files
		t.files, t.filesGen = nil, 0
	}
	call := t.filesBuild
	if call == nil || call.gen != snap.gen {
		call = &filesBuildCall{gen: snap.gen, done: make(chan struct{})}
		t.filesBuild = call
		go a.runFilesBuild(t, snap, call)
	}
	t.filesMu.Unlock()
	if stale != nil {
		stale.Close()
	}
	timer := time.NewTimer(ensureFilesTimeout)
	defer timer.Stop()
	select {
	case <-call.done:
		return call.fc, call.home, call.err
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case <-timer.C:
		// 构建还在跑（可能卡在 NewSession），登记保留，后续调用
		// 加入同一次构建，不另起 goroutine。
		return nil, "", fmt.Errorf("连接 SFTP 超时，请重试")
	}
}

// runFilesBuild 构建 goroutine：建好后锁内三重检查安装，
// 结果写入 call 后关 done 唤醒等待者。panic 也清登记并唤醒，
// 不让之后每次 ensureFiles 都等满超时。
func (a *app) runFilesBuild(t *tab, snap sessSnap, call *filesBuildCall) {
	completed := false
	// 注册顺序：panic 时先 recoverPanic 记日志弹窗，再清理登记唤醒等待者，
	// 等待者醒来时构建 goroutine 已收尾完。
	defer func() {
		if completed {
			return
		}
		t.filesMu.Lock()
		if call.err == nil {
			call.err = fmt.Errorf("连接 SFTP 出错，请重试")
		}
		call.fc, call.home = nil, ""
		if t.filesBuild == call {
			t.filesBuild = nil
		}
		t.filesMu.Unlock()
		close(call.done)
	}()
	defer recoverPanic("SFTP 连接")
	fc, home, err := buildFilesClient(snap)
	var toClose []*files.Client // 关客户端一律锁外做，不堵 filesMu
	func() {
		t.filesMu.Lock()
		defer t.filesMu.Unlock()
		if err == nil {
			cur := t.snapshot()
			switch {
			case cur.closed || cur.gen != snap.gen:
				toClose = append(toClose, fc) // 已换会话/关标签，迟到客户端不安装
				fc, home, err = nil, "", fmt.Errorf("连接已断开")
			case t.files != nil && t.filesGen == snap.gen && !t.filesPoisoned[t.files]:
				toClose = append(toClose, fc) // 已有同代数客户端，用现成的
				fc, home = t.files, ""
			default:
				if t.files != nil && !t.filesPoisoned[t.files] {
					toClose = append(toClose, t.files)
				}
				t.files, t.filesGen = fc, snap.gen
			}
		}
		call.fc, call.home, call.err = fc, home, err
		if t.filesBuild == call {
			t.filesBuild = nil
		}
	}()
	for _, c := range toClose {
		c.Close()
	}
	close(call.done)
	completed = true
}

// 传树节点目录，文件菜单传当前目录）。
func (a *app) openNameIn(t *tab, mode, target, dir string) {
	a.nameMode, a.nameTarget, a.nameDir = mode, target, dir
	a.nameTab, a.nameGen = t, t.snapshot().gen // 绑定打开时标签与代数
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
			in := ui.TextInput(a.nameInput).Placeholder("名称").OnSubmit(a.submitName)
			if a.nameMode == "rename" {
				in.SetTextSelection(0, len([]rune(a.nameInput.Peek())))
			}
			in.Label("名称").Style(inputStyle, s.Width(s.Fill), s.MinWidth(0)).AutoFocus()
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).OnClick(func() { a.nameOpen.Set(false) })
			ui.PrimaryButton("保存").Style(dlgBtnPrimary).OnClick(a.submitName)
		})
	})
}

func (a *app) submitName() {
	name := strings.TrimSpace(a.nameInput.Peek())
	t, gen := a.nameTab, a.nameGen
	if name != "" && strings.Contains(name, "/") {
		errorDialog("名称不合法", "名称里不能有 /，换个名字。")
		return
	}
	if name == "" {
		return
	}
	if !a.intentCurrent(t, gen) {
		a.nameOpen.Set(false)
		errorDialog("操作已取消", staleIntentMsg)
		return
	}
	snap := t.snapshot()
	// 启动 goroutine 前原子取+登记，毒化抢关不关掉刚取到的客户端。
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil {
		release()
		a.nameOpen.Set(false)
		errorDialog("操作已取消", staleIntentMsg)
		return
	}
	a.nameOpen.Set(false)
	mode, target, dir := a.nameMode, a.nameTarget, a.nameDir
	if dir == "" {
		dir = t.fileDir
	}
	go func() {
		defer recoverPanic("SFTP")
		defer release()
		// 与上传/编辑器保存同门：重命名新旧路径一次登记。
		gatePaths := []string{files.Join(dir, name)}
		if mode == "rename" {
			gatePaths = append(gatePaths, files.Join(dir, target))
		}
		gctx, gcancel := context.WithTimeout(context.Background(), remoteOpTimeout)
		gateRelease, gerr := a.acquireRemoteGate(gctx, sessIdentity(snap), gatePaths...)
		gcancel()
		if gerr != nil {
			a.onMainIfCurrent(t, snap, func() {
				errorDialogRaw("操作失败", "同一目标有传输或操作在进行，等它完成再试。", gerr.Error())
			})
			return
		}
		defer gateRelease()
		var err error
		already := false
		err = t.runFilesOpTimeout(fc, release, remoteOpTimeout, func() error {
			switch mode {
			case "rename":
				return fc.Rename(files.Join(dir, target), files.Join(dir, name))
			case "newfile":
				exists, clear := existsTimeout(t, context.Background(), fc, release, files.Join(dir, name), 10*time.Second)
				if !clear {
					return fmt.Errorf("目标是否存在没查清")
				}
				if exists {
					already = true
					return nil
				}
				return fc.CreateFile(files.Join(dir, name))
			default:
				return fc.Mkdir(files.Join(dir, name))
			}
		})
		if already {
			a.onMainIfCurrent(t, snap, func() {
				errorDialog("已存在", name+" 已存在，换个名字。")
			})
			return
		}
		a.onMainIfCurrent(t, snap, func() {
			if err != nil {
				errorDialogRaw("操作失败", errHuman, err.Error())
			}
			if t.tree != nil {
				t.tree.Invalidate(dir)
				a.loadTreeChildren(t, dir)
			}
			a.loadDirMode(t, "", navFresh)
		})
	}()
}

func (a *app) deleteFileDialog() {
	ui.Dialog(a.delFileOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM))
		ui.Text(func() string { return "删除 " + a.delTarget.Name + "？" }).Style(dlgTitle)
		ui.Text(func() string {
			dir := a.delDir
			if dir == "" && a.delTab != nil {
				dir = a.delTab.fileDir
			}
			full := files.Join(dir, a.delTarget.Name)
			if a.delTarget.IsDir {
				return "目录 " + full + " 会连同里面所有内容一起删掉，删了找不回来。"
			}
			return "文件 " + full + " 删了找不回来。"
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.delFileOpen.Set(false) })
			ui.Button("删除").Style(dlgBtnDanger).OnClick(func() {
				a.delFileOpen.Set(false)
				t, gen := a.delTab, a.delGen
				if !a.intentCurrent(t, gen) {
					errorDialog("操作已取消", staleIntentMsg)
					return
				}
				snap := t.snapshot()
				fc, release := t.filesClientForAcquire(snap)
				if fc == nil {
					release()
					errorDialog("操作已取消", staleIntentMsg)
					return
				}
				target, dir := a.delTarget, a.delDir
				if dir == "" {
					dir = t.fileDir
				}
				removed := files.Join(dir, target.Name)
				if files.IsProtectedPath(removed) {
					release()
					errorDialog("不能删除", removed+" 是系统关键目录，拒绝删除。")
					return
				}
				go func() {
					defer recoverPanic("删除")
					defer release()
					gctx, gcancel := context.WithTimeout(context.Background(), remoteOpTimeout)
					gateRelease, gerr := a.acquireRemoteGate(gctx, sessIdentity(snap), removed)
					gcancel()
					if gerr != nil {
						a.onMainIfCurrent(t, snap, func() {
							errorDialogRaw("删除失败 "+target.Name, "同一目标有传输或操作在进行，等它完成再试。", gerr.Error())
						})
						return
					}
					defer gateRelease()
					err := t.runFilesOpTimeout(fc, release, remoteOpTimeout, func() error {
						return fc.RemoveAll(removed)
					})
					a.onMainIfCurrent(t, snap, func() {
						if err != nil {
							errorDialogRaw("删除失败 "+target.Name, errHuman, err.Error())
						}
						a.afterRemove(t, removed)
					})
				}()
			})
		})
	})
}

// chmodBitValues 弹窗 9 个勾选对应的权限位 rwxrwxrwx。
var chmodBitValues = [9]uint32{
	0o400, 0o200, 0o100, 0o040, 0o020, 0o010, 0o004, 0o002, 0o001,
}

var chmodSpecialValues = [3]uint32{0o4000, 0o2000, 0o1000}

// chmodPerm 勾选的 rwx 位 + 勾选的特殊位（显式显示，不再暗中保留）。
func (a *app) chmodPerm() uint32 {
	var p uint32
	for i, v := range chmodBitValues {
		if a.chmodBits[i].Get() {
			p |= v
		}
	}
	for i, v := range chmodSpecialValues {
		if a.chmodSpecial[i] != nil && a.chmodSpecial[i].Get() {
			p |= v
		}
	}
	return p
}

func (a *app) setChmodBits(p uint32) {
	for i, v := range chmodBitValues {
		a.chmodBits[i].Set(p&v != 0)
	}
	for i, v := range chmodSpecialValues {
		if a.chmodSpecial[i] != nil {
			a.chmodSpecial[i].Set(p&v != 0)
		}
	}
}

// chmodDanger 特殊位 + 组/其他可写：setuid 文件人人可改是提权洞。
func (a *app) chmodDanger() bool {
	p := a.chmodPerm()
	return p&0o6000 != 0 && p&0o022 != 0
}

// openChmodIn 打开修改权限弹窗，勾选按当前权限初始化；
// 文件夹后台统计递归项数供确认提示。dir 为目标所在目录。
func (a *app) openChmodIn(t *tab, e files.Entry, dir string) {
	if e.Mode&os.ModeSymlink != 0 {
		// 链接本身权限无意义（显示 777），chmod 会改到目标文件，禁用。
		errorDialog("不能改链接权限", e.Name+" 是符号链接，改权限会改到链接目标文件。进到目标所在目录改目标本身。")
		return
	}
	a.chmodTarget, a.chmodDir = e, dir
	a.chmodTab, a.chmodGen = t, t.snapshot().gen // 绑定打开时标签与代数
	a.setChmodBits(files.PermBits(e.Mode))
	a.chmodCount.Set(-1)
	a.chmodOpen.Set(true)
	if !e.IsDir || t == nil {
		return
	}
	snap := t.snapshot()
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil {
		release()
		return
	}
	name := e.Name
	go func() {
		defer recoverPanic("修改权限")
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		n, err := fc.CountRecursiveCtx(ctx, files.Join(dir, name))
		cancel()
		a.onMainIfCurrent(t, snap, func() {
			if err == nil && a.chmodTarget.Name == name && a.chmodTab == t && a.chmodGen == snap.gen {
				a.chmodCount.Set(n)
			}
		})
	}()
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
					read := ui.Checkbox(a.chmodBits[r.base], "读取").Label(r.label + "读取")
					if r.base == 0 {
						read.AutoFocus()
					}
					ui.Checkbox(a.chmodBits[r.base+1], "写入").Label(r.label + "写入")
					ui.Checkbox(a.chmodBits[r.base+2], "执行").Label(r.label + "执行")
				})
			})
		}
		ui.Column().Style(s.Gap(space2)).Children(func() {
			ui.Text("特殊位").Style(s.FontSize(textBody),
				s.TextColor(cText), s.Background(cPanel),
				s.Padding(0, space2), s.NoShrink(true))
			ui.Row().Style(s.Gap(space5), s.Align(s.Center), s.Justify(s.SpaceBetween),
				s.Padding(12, 14), s.BorderWidth(1),
				s.BorderColor(cBorder), s.Radius(radiusControl)).Children(func() {
				ui.Checkbox(a.chmodSpecial[0], "setuid").Label("setuid")
				ui.Checkbox(a.chmodSpecial[1], "setgid").Label("setgid")
				ui.Checkbox(a.chmodSpecial[2], "sticky").Label("sticky")
			})
		})
		ui.Show(func() bool { return a.chmodDanger() }, func() {
			ui.Text("警告：setuid/setgid 与组/其他可写同时存在，其他用户能改这个文件并借所有者身份运行。").Style(s.FontSize(textCaption), s.TextColor(cOrange))

		})
		// 文件夹默认递归应用到子项，不设勾选；弹窗不写说明，应用时弹确认报项数。
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).OnClick(func() { a.chmodOpen.Set(false) })
			ui.PrimaryButton("应用权限").Style(dlgBtnPrimary).OnClick(a.submitChmod)
		})
	})
	alertDialog(a.chmodConfirm, "递归修改权限？",
		func() string {
			if n := a.chmodCount.Get(); n >= 0 {
				return a.chmodTarget.Name + " 及全部子项共 " + fmt.Sprint(n) +
					" 项的 rwx 权限都会改成所选权限（子项各自保留原有特殊位，根目录特殊位按所选），确认？"
			}
			return a.chmodTarget.Name + " 及全部子项的 rwx 权限都会改成所选权限（子项各自保留原有特殊位，根目录特殊位按所选），确认？"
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
	t, gen := a.chmodTab, a.chmodGen
	if !a.intentCurrent(t, gen) {
		errorDialog("操作已取消", staleIntentMsg)
		return
	}
	snap := t.snapshot()
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil {
		release()
		errorDialog("操作已取消", staleIntentMsg)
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
		defer release()
		gctx, gcancel := context.WithTimeout(context.Background(), remoteOpTimeout)
		gateRelease, gerr := a.acquireRemoteGate(gctx, sessIdentity(snap), files.Join(dir, target.Name))
		gcancel()
		if gerr != nil {
			a.onMainIfCurrent(t, snap, func() {
				errorDialogRaw("修改权限失败 "+target.Name, "同一目标有传输或操作在进行，等它完成再试。", gerr.Error())
			})
			return
		}
		defer gateRelease()
		var err error
		if recursive {
			ctx, cancel := context.WithTimeout(context.Background(), remoteOpTimeout)
			_, err = fc.ChmodRecursiveCtx(ctx, files.Join(dir, target.Name), perm)
			cancel()
		} else {
			err = t.runFilesOpTimeout(fc, release, remoteOpTimeout, func() error {
				return fc.Chmod(files.Join(dir, target.Name), perm)
			})
		}
		a.onMainIfCurrent(t, snap, func() {
			if err != nil {
				errorDialogRaw("修改权限失败 "+target.Name, errHuman, err.Error())
			}
			a.loadDirMode(t, "", navFresh)
		})
	}()
}
