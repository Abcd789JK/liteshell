// 远程文件编辑器：独立窗口，VS Code 样式（标签条/面包屑/状态栏），保存写回远程。
// 大文件和二进制不打开；换行风格保留原样，保存失败不丢内容。
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/textfile"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// openEditor 双击/右键编辑远程文本文件。
func (a *app) openEditor(t *tab, e files.Entry) {
	snap := t.snapshot()
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil || e.IsDir {
		release()
		return
	}
	remote := files.Join(t.fileDir, e.Name)
	if e.Size > textfile.MaxSize {
		release()
		errorDialog("文件太大",
			fmt.Sprintf("%s 有 %s，超过 2 MB，不在应用内打开，请下载后编辑。",
				e.Name, files.FormatSize(e.Size)))
		return
	}
	go func() {
		defer recoverPanic("编辑")
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), editorSaveTimeout)
		defer cancel()
		data, err := fc.ReadFileCtx(ctx, remote, textfile.MaxSize)
		if err != nil {
			a.onMainIfCurrent(t, snap, func() {
				errorDialogRaw("打开失败 "+e.Name, errHuman, err.Error())
			})
			return
		}
		if err := textfile.Check(data); err != nil {
			a.onMainIfCurrent(t, snap, func() {
				errorDialogRaw("不能编辑 "+e.Name, errHuman, err.Error())
			})
			return
		}
		ending := textfile.Ending(data)
		a.onMainIfCurrent(t, snap, func() {
			a.showEditor(t, e.Name, remote, string(data), ending)
		})
	}()
}

// showEditor 开编辑器窗口，主线程调用。内容按原文进 Buffer，
// Buffer 记住每行换行，保存时 WriteTo 原样写回。
func (a *app) showEditor(t *tab, name, remote, content, ending string) {
	buf := editor.NewBuffer(content)
	lang := languageFor(name)
	buf.SetLanguage(lang)
	st := &editor.State{Buffer: buf, LineNumbers: editor.LineNumbersOn, KeepScrollbars: true,
		Font: editor.Font{Size: textBody}, LineHeight: 1.5, BracketColors: true,
		Theme: vscodeEditorTheme(), RenderFindBar: vscodeFindBar, NoStickyScroll: true}
	status := ui.NewSignal("已打开")
	closed := &atomic.Bool{}
	ed := &editorWin{alerts: newAlertCenter(), app: a, tab: t, gen: t.snapshot().gen, name: name, remote: remote, ending: ending,
		buf: buf, st: st, lang: lang, status: status, closed: closed,
		baseline: files.ContentHash([]byte(content))}
	st.ContextMenu = ed.contextMenu
	st.OnInput = func(ev editor.InputEvent) bool {
		if ev.Kind != editor.InputKeyDown {
			return false
		}
		if ev.Key == ui.KeyS && ev.Mods&ui.Cmd != 0 {
			ed.save(false)
			return true
		}
		// Shift+Alt+F 格式化文档，和 VS Code 同款；只有 JSON 有格式化器。
		if ev.Key == ui.KeyF && ev.Mods == ui.Shift|ui.Alt && isJSONFile(name) {
			ed.formatJSON()
			return true
		}
		return false
	}
	// 按上次关闭的大小开窗（没存过默认 900×640），钳进主屏工作区。
	cur := a.getSettings()
	ew, eh := settings.EditorSize(cur.EditorWidth, cur.EditorHeight)
	var areas []settings.Rect
	primary := 0
	for i, d := range mygo.Screen.Displays() {
		areas = append(areas, settings.Rect{X: d.WorkArea.X, Y: d.WorkArea.Y,
			Width: d.WorkArea.Width, Height: d.WorkArea.Height})
		if d.Primary {
			primary = i
		}
	}
	fit := settings.FitToWorkArea(settings.WindowState{Width: ew, Height: eh}, areas, primary)
	ed.lastW, ed.lastH = fit.Width, fit.Height
	win := mygo.NewWindow(mygo.WindowOptions{
		BackgroundColor: windowBG,
		Title:           name + " — " + remote,
		Width:           fit.Width,
		Height:          fit.Height,
		MinWidth:        480,
		MinHeight:       320,
		Content: ui.View(func() {
			installThemes()
			ed.view()
			ed.alerts.mount()
		}),
	})
	setWindowIcon(win)
	ed.win = win
	a.editors = append(a.editors, ed)
	win.OnClose(func(e *mygo.CloseEvent) {
		if !buf.Modified() {
			closed.Store(true)
			return
		}
		e.PreventDefault()
		ed.confirmClose()
	})
	// 记录非最大化/最小化时的大小，关闭时存下次开窗用。
	win.OnResize(func() {
		if win.IsMaximized() || win.IsMinimized() {
			return
		}
		if b := win.Bounds(); b.Width > 0 && b.Height > 0 {
			ed.lastW, ed.lastH = b.Width, b.Height
		}
	})
	win.OnClosed(func() {
		closed.Store(true)
		ed.alerts.cancelAll()
		if ed.lastW > 0 && ed.lastH > 0 {
			w, h := ed.lastW, ed.lastH
			a.updateSettings(func(s *settings.Settings) {
				s.EditorWidth, s.EditorHeight = w, h
			})
		}
		for i, e := range a.editors {
			if e == ed {
				a.editors = append(a.editors[:i], a.editors[i+1:]...)
				break
			}
		}
	})
	// 标题带未保存标记，定时核对 Modified 变化。
	go func() {
		defer recoverPanic("编辑")
		was := false
		for range time.Tick(400 * time.Millisecond) {
			if closed.Load() {
				return
			}
			if mod := buf.Modified(); mod != was {
				was = mod
				title := name + " — " + remote
				if mod {
					title = "● " + title
				}
				mygo.RunOnMain(func() { win.SetTitle(title) })
			}
		}
	}()
}

type editorWin struct {
	lastW          int // 最近一次非最大化窗口宽高，关闭时存设置
	lastH          int
	app            *app
	tab            *tab
	gen            int64 // 打开时会话代数，保存时不一致不写新会话
	win            *mygo.Window
	name           string
	remote         string
	ending         string
	buf            *editor.Buffer
	st             *editor.State
	lang           *editor.Language
	status         *ui.Signal[string]
	closed         *atomic.Bool
	saving         atomic.Bool
	closing        atomic.Bool
	closeAfterSave atomic.Bool
	alerts         *alertCenter
	baseline       string // 打开/上次保存时远程内容哈希，保存前查冲突
}

// save 写回远程；closeAfter 为真时保存成功后关窗口。失败弹窗，内容保留。
func (ed *editorWin) save(closeAfter bool) {
	if closeAfter {
		ed.closeAfterSave.Store(true)
	}
	if !ed.saving.CompareAndSwap(false, true) {
		return
	}
	// 按原换行风格还原（Buffer 内部是 LF）；快照留着核对保存期间有没有新改动。
	snapshot := ed.buf.String()
	data := textfile.Restore(snapshot, ed.ending)
	ed.status.Set("保存中…")
	go func() {
		defer recoverPanic("保存")
		defer ed.saving.Store(false)
		// 本次保存没把窗口关掉（失败/冲突取消/保存期间新改动）就清标志，
		// 下次普通保存不误关窗；真关窗时标志已被 Swap 消费。
		defer ed.closeAfterSave.Store(false)
		snap := ed.tab.snapshot()
		if ed.app.closed.Load() || snap.closed || snap.sess == nil || snap.gen != ed.gen {
			ed.alerts.error("保存失败", "连接已切换，内容还在编辑器里，复制出来再处理。")
			runOnMain(func() { ed.status.Set("保存失败：连接已切换") })
			return
		}
		fc, release := ed.tab.filesClientForAcquire(snap)
		if fc == nil {
			ed.alerts.error("保存失败", "连接已断开，内容还在编辑器里，复制出来再处理。")
			runOnMain(func() { ed.status.Set("保存失败：连接已断开") })
			return
		}
		defer release()
		id := ed.app.startTransfer(transfers.Upload, ed.name, "内置编辑器", ed.remote, int64(len(data)))
		err := ed.writeWithTimeout(fc, sessIdentity(snap), data, ed.baseline)
		if errors.Is(err, files.ErrRemoteChanged) {
			// 远程已被改：不静默覆盖，问用户强制覆盖还是取消保留。
			ed.app.finishTransfer(id, err)
			runOnMain(func() { ed.status.Set("远程文件已被修改，未保存") })
			if ed.alerts.ask(&alertReq{kind: alertConfirm, title: "远程文件已被修改",
				body:    ed.name + " 在你打开后被其他人或程序改过。强制覆盖会丢掉那边的修改。",
				buttons: []alertButton{{label: "取消"}, {label: "强制覆盖", danger: true}}}) != 1 {
				return
			}
			if cur := ed.tab.snapshot(); ed.app.closed.Load() || cur.gen != ed.gen || cur.sess == nil {
				ed.alerts.error("保存失败", "连接已切换，内容还在编辑器里，复制出来再处理。")
				runOnMain(func() { ed.status.Set("保存失败：连接已切换") })
				return
			}
			id = ed.app.startTransfer(transfers.Upload, ed.name, "内置编辑器", ed.remote, int64(len(data)))
			err = ed.writeWithTimeout(fc, sessIdentity(snap), data, "")
		}
		ed.app.finishTransfer(id, err)
		if err != nil {
			ed.alerts.errorRaw("保存失败 "+ed.name, "内容还在编辑器里，没有丢。", err.Error())
			runOnMain(func() { ed.status.Set("保存失败") })
			return
		}
		ed.baseline = files.ContentHash(data)
		runOnMain(func() {
			if ed.buf.String() != snapshot {
				// 保存期间又打了字：那部分没传上去，不标已保存、不关窗口。
				ed.status.Set("已保存，之后的新改动未保存")
				return
			}
			ed.buf.MarkSaved()
			ed.status.Set("已保存 " + time.Now().Format("15:04:05"))
			if closeAfter || ed.closeAfterSave.Swap(false) {
				ed.closed.Store(true)
				ed.win.Destroy()
			}
		})
		// 刷新 SFTP 列表里的大小/时间（仍是同一会话才刷）。
		ed.app.onMainIfCurrent(ed.tab, snap, func() {
			ed.app.loadDirMode(ed.tab, "", navFresh)
		})
	}()
}

// editorSaveTimeout 编辑器保存上限，服务器假死不无限挂。
var editorSaveTimeout = 60 * time.Second

// writeWithTimeout 保存带超时：独占通道随 ctx 超时关闭打断阻塞写，
// 内容还在编辑器里可重试，不误伤共享客户端。写前先进传输目标门
// （与上传/删除/重命名同门、含会话 identity），同目标传输在跑时
// 等它完成再写，不并发覆盖；冲突询问期间不占门，每次写单独拿。
func (ed *editorWin) writeWithTimeout(fc *files.Client, identity string, data []byte, baseline string) error {
	gctx, gcancel := context.WithTimeout(context.Background(), remoteOpTimeout)
	gateRelease, gerr := ed.app.acquireRemoteGate(gctx, identity, ed.remote)
	gcancel()
	if gerr != nil {
		return fmt.Errorf("同一目标有传输或操作在进行，等它完成再保存：%w", gerr)
	}
	defer gateRelease()
	ctx, cancel := context.WithTimeout(context.Background(), editorSaveTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- fc.WriteFileCheckedCtx(ctx, ed.remote, data, baseline) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// 独占通道已由 ctx 超时关闭打断写，不关共享客户端误伤传输。
		<-done
		return fmt.Errorf("保存超时（%s），内容还在编辑器里，请重试", editorSaveTimeout)
	}
}

// contextMenu 编辑器右键菜单的追加项：原有剪切/复制/粘贴等由编辑器组件
// 自己出，这里只加「格式化文档」。和 VS Code 一样，没有格式化器的文件
// （非 JSON）不显示这一项。
func (ed *editorWin) contextMenu(m *ui.Menu) {
	if !isJSONFile(ed.name) {
		return
	}
	m.Item("格式化文档").Shortcut(ui.Shift|ui.Alt, ui.KeyF).OnClick(ed.formatJSON)
}

// isJSONFile 是否 JSON 文件（.jsonc 带注释，标准库排不了，不算）。
func isJSONFile(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".json")
}

// formatJSONText 把 JSON 按 2 空格缩进重排。json.Indent 只动空白，
// 键顺序、数字与字符串写法原样保留；语法错误返回 err，原文不动。
// 原文末尾有换行时结果也带换行。
func formatJSONText(src string) (string, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(src), "", "  "); err != nil {
		return "", err
	}
	out := buf.String()
	if strings.HasSuffix(src, "\n") && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out, nil
}

// formatJSON 格式化当前 JSON 文档：只排版不保存，改动走 Buffer 的
// Modified/撤销机制（整篇替换是一步撤销）。光标按行列尽量留原处、
// 滚动位置保留；排版后行数变了，光标行钳到末行内。
func (ed *editorWin) formatJSON() {
	if !isJSONFile(ed.name) {
		return
	}
	src := ed.buf.String()
	out, err := formatJSONText(src)
	if err != nil {
		ed.status.Set("JSON 格式错误，未格式化")
		ed.alerts.errorRaw("JSON 格式错误", "文档没有改动，修好语法再格式化。", err.Error())
		return
	}
	if out == src {
		ed.status.Set("已是格式化状态")
		return
	}
	pos := ed.st.CursorPos()
	scroll := ed.st.ScrollY()
	ed.buf.Set(out)
	if pos.Line >= ed.buf.LineCount() {
		pos.Line = ed.buf.LineCount() - 1
	}
	if n := len(ed.buf.Line(pos.Line)); pos.Col > n {
		pos.Col = n
	}
	ed.st.Select(ed.buf.Offset(pos), ed.buf.Offset(pos))
	ed.st.SetScrollY(scroll)
	ed.status.Set("已格式化，未保存")
}

// languageFor 按扩展名识别高亮语言，.env/.service 这类按 ini 高亮。
func languageFor(name string) *editor.Language {
	if lang := editor.LanguageFor(name); lang != nil {
		return lang
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".env", ".service", ".timer", ".mount", ".socket", ".target":
		return editor.LanguageFor("x.ini")
	}
	return nil
}

// view 编辑器窗口：圆角卡片（标签条+面包屑+编辑区）+ 材质灰状态栏。
func (ed *editorWin) view() {
	ui.Column().Style(fill, s.Background(cWindow)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(space4, space4, space2)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Background(cPanel),
				s.Radius(radiusPanel), s.BorderWidth(1), s.BorderColor(cBorder)).Children(func() {
				ed.tabBar()
				ed.breadcrumb()
				editor.View(ed.st).Style(s.Grow(1), s.Width(s.Fill)).Focus()
			})
		})
		ed.statusBar()
	})
}

// tabBar 顶部标签条：文件名标签（未保存圆点/关闭钮）+ 保存按钮。
func (ed *editorWin) tabBar() {
	ui.Row().Style(s.Height(32), s.Padding(0, space3, 0, 0), s.Gap(space3), s.Align(s.Center),
		s.Background(cMaterial), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cBorder),
		s.Radius(radiusPanel, radiusPanel, 0, 0)).Children(func() {
		ui.Row().Style(s.Height(32), s.Padding(0, space3, 0, space5), s.Gap(space3), s.Align(s.Center),
			s.Background(cPanel), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cAccent),
			s.NoShrink(true)).Children(func() {
			ui.Icon(iconSized(iconFile, 14)).Style(s.FontSize(textBody), s.TextColor(cMuted), s.NoShrink(true))
			ui.Text(ed.name).Style(s.FontSize(textBody), s.TextColor(cText), s.MaxLines(1))
			// 未保存圆点与关闭钮同位：改了显圆点（点它也走关闭确认），没改显 ×。
			ui.Row().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center),
				s.Radius(radiusSmall), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed))).
				Focusable().Role(ui.RoleButton).Label("关闭编辑器").Tooltip("关闭").
				OnClick(ed.requestClose).Children(func() {
				ui.Show(func() bool { _ = ed.st.Version(); return ed.buf.Modified() }, func() {
					ui.Text("●").Style(s.FontSize(9), s.TextColor(cMuted)).Label("未保存")
				})
				ui.Show(func() bool { _ = ed.st.Version(); return !ed.buf.Modified() }, func() {
					ui.Icon(iconSized(iconClose, 12)).Style(s.FontSize(textCaption), s.TextColor(cMuted))
				})
			})
		})
		ui.Spacer()
		ui.PrimaryButton("保存").Style(btnPrimary, s.Height(28)).OnClick(func() { ed.save(false) })
	})
}

// breadcrumb 面包屑：远程路径分段，末段是文件名。
func (ed *editorWin) breadcrumb() {
	segs := breadcrumbSegs(ed.remote)
	ui.Row().Style(s.Height(26), s.Padding(0, space5), s.Gap(space2), s.Align(s.Center),
		s.Background(cPanel), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
		for i, seg := range segs {
			if i > 0 {
				ui.Icon(iconSized(iconChevR, 12)).Style(s.FontSize(textCaption), s.TextColor(cMuted), s.NoShrink(true))
			}
			col := cMuted
			if i == len(segs)-1 {
				col = cText
			}
			ui.Text(seg).Style(s.FontSize(textCaption), s.TextColor(col), s.MaxLines(1),
				s.NoShrink(i == len(segs)-1))
		}
	})
}

// breadcrumbSegs 把远程路径拆成面包屑段：/etc/app/config.yaml → [/, etc, app, config.yaml]。
func breadcrumbSegs(remote string) []string {
	parts := strings.FieldsFunc(remote, func(r rune) bool { return r == '/' })
	if strings.HasPrefix(remote, "/") {
		return append([]string{"/"}, parts...)
	}
	if len(parts) == 0 {
		return []string{remote}
	}
	return parts
}

// statusBar 底部状态栏：材质灰底次要灰字，未保存状态字转橙；
// 左保存状态，右行列/编码/换行/语言。
func (ed *editorWin) statusBar() {
	gray := s.TextColor(cMuted)
	ui.Row().Style(s.Height(24), s.Padding(0, space5), s.Gap(space5), s.Align(s.Center),
		s.Background(cMaterial)).Children(func() {
		ui.Text(func() string {
			_ = ed.st.Version()
			if ed.buf.Modified() {
				return "● 未保存"
			}
			return ed.status.Get()
		}).Style(s.Dynamic(func() s.Attr {
			_ = ed.st.Version()
			if ed.buf.Modified() {
				return s.Of(s.TextColor(cOrange), s.FontSize(textCaption), s.MaxLines(1))
			}
			return s.Of(gray, s.FontSize(textCaption), s.MaxLines(1))
		})).Role(ui.RoleStatus)
		ui.Spacer()
		ui.Text(func() string {
			p := ed.st.CursorPos()
			return fmt.Sprintf("行 %d，列 %d", p.Line+1, p.Col+1)
		}).Style(gray, s.FontSize(textCaption), s.MaxLines(1), s.NoShrink(true))
		ui.Text("UTF-8").Style(gray, s.FontSize(textCaption), s.NoShrink(true))
		ending := ed.ending
		if ending == "" {
			ending = "LF"
		}
		ui.Text(ending).Style(gray, s.FontSize(textCaption), s.NoShrink(true))
		ui.Text(languageLabel(ed.lang, ed.name)).Style(gray, s.FontSize(textCaption), s.MaxLines(1), s.NoShrink(true))
	})
}

// languageLabel 状态栏语言名：识别到的用语言名，没有按纯文本。
func languageLabel(lang *editor.Language, name string) string {
	if lang != nil && lang.Name != "" {
		return lang.Name
	}
	return "纯文本"
}

// requestClose 标签关闭钮：未保存先确认，和窗口关闭同一套。
func (ed *editorWin) requestClose() {
	if !ed.buf.Modified() {
		ed.closed.Store(true)
		if ed.win != nil {
			ed.win.Destroy()
		}
		return
	}
	ed.confirmClose()
}

// confirmClose 未保存确认弹窗。
func (ed *editorWin) confirmClose() {
	if !ed.closing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer ed.closing.Store(false)
		defer recoverPanic("编辑")
		switch ed.alerts.ask(&alertReq{kind: alertConfirm, title: "未保存的修改",
			body: ed.name + " 改了还没保存。",
			buttons: []alertButton{{label: "取消"}, {label: "不保存关闭", danger: true},
				{label: "保存并关闭", primary: true}}}) {
		case 1:
			ed.closed.Store(true)
			mygo.RunOnMain(func() {
				if ed.win != nil {
					ed.win.Destroy()
				}
			})
		case 2:
			// save 开头读 buf、写 status，必须在主线程。
			mygo.RunOnMain(func() { ed.save(true) })
		}
	}()
}

// vscodeEditorTheme 高亮配色向 VS Code Dark+/Light+ 靠，粗细全常规。
func vscodeEditorTheme() *editor.Theme {
	th := &editor.Theme{
		Background:        s.LightDark(s.Hex("#FFFFFF"), s.Hex("#1E1E1E")),
		Text:              s.LightDark(s.Hex("#1F1F1F"), s.Hex("#D4D4D4")),
		LineNumber:        s.LightDark(s.Hex("#237893"), s.Hex("#858585")),
		ActiveLineNumber:  s.LightDark(s.Hex("#0B216F"), s.Hex("#C6C6C6")),
		ActiveLine:        s.LightDark(s.Hex("#F5F5F5"), s.Hex("#2A2D2E")),
		ActiveLineGutter:  s.LightDark(s.Hex("#F5F5F5"), s.Hex("#2A2D2E")),
		Selection:         s.LightDark(s.Hex("#ADD6FF"), s.Hex("#264F78")),
		InactiveSelection: s.LightDark(s.Hex("#E5EBF1"), s.Hex("#3A3D41")),
		Cursor:            s.LightDark(s.Hex("#000000"), s.Hex("#AEAFAD")),
		MatchingBracket:   s.LightDark(s.Hex("#B9D9B9"), s.Hex("#515C6A")),
		Brackets: [4]s.Color{
			s.LightDark(s.Hex("#0431FA"), s.Hex("#FFD700")),
			s.LightDark(s.Hex("#2A7F2A"), s.Hex("#DA70D6")),
			s.LightDark(s.Hex("#7B3814"), s.Hex("#179FFF")),
			s.LightDark(s.Hex("#0431FA"), s.Hex("#FFD700")),
		},
		Match:             s.LightDark(s.RGBA(234, 92, 0, 0.33), s.RGBA(234, 92, 0, 0.33)),
		CurrentMatch:      s.LightDark(s.RGBA(165, 113, 0, 0.45), s.RGBA(165, 113, 0, 0.55)),
		Occurrence:        s.LightDark(s.RGBA(173, 214, 255, 0.45), s.RGBA(38, 79, 120, 0.45)),
		IndentGuide:       s.LightDark(s.Hex("#D3D3D3"), s.Hex("#404040")),
		ActiveIndentGuide: s.LightDark(s.Hex("#939393"), s.Hex("#707070")),
		Whitespace:        s.LightDark(s.Hex("#BFBFBF"), s.Hex("#525252")),
	}
	tok := func(k editor.TokenKind, light, dark string) {
		th.Tokens[k].Color = s.LightDark(s.Hex(light), s.Hex(dark))
	}
	tok(editor.TokenKeyword, "#0000FF", "#569CD6")
	tok(editor.TokenOperator, "#000000", "#D4D4D4")
	tok(editor.TokenType, "#267F99", "#4EC9B0")
	tok(editor.TokenFunction, "#795E26", "#DCDCAA")
	tok(editor.TokenVariable, "#001080", "#9CDCFE")
	tok(editor.TokenProperty, "#001080", "#9CDCFE")
	tok(editor.TokenConstant, "#0070C1", "#4FC1FF")
	tok(editor.TokenNumber, "#098658", "#B5CEA8")
	tok(editor.TokenString, "#A31515", "#CE9178")
	tok(editor.TokenEscape, "#EE0000", "#D7BA7D")
	tok(editor.TokenRegexp, "#811F3F", "#D16969")
	tok(editor.TokenComment, "#008000", "#6A9955")
	tok(editor.TokenTag, "#800000", "#569CD6")
	tok(editor.TokenAttribute, "#D40000", "#9CDCFE")
	tok(editor.TokenMeta, "#0000FF", "#569CD6")
	tok(editor.TokenHeading, "#000080", "#569CD6")
	tok(editor.TokenLink, "#267F99", "#4EC9B0")
	tok(editor.TokenCode, "#A31515", "#CE9178")
	tok(editor.TokenInserted, "#098658", "#B5CEA8")
	tok(editor.TokenDeleted, "#A31515", "#CE9178")
	tok(editor.TokenInvalid, "#CD3131", "#F44747")
	th.Tokens[editor.TokenEmphasis].Italic = true
	return th
}

// vscodeFindBar 查找条照 VS Code 量级：描边小面板、Aa/ab/.* 开关、计数、上下/关闭。
func vscodeFindBar(bar ui.Element, f *editor.FindBar) {
	bar.Style(s.Padding(space2, space3), s.Gap(space2), s.Background(cPanel),
		s.BorderWidth(1), s.BorderColor(cBorder), s.Radius(radiusSmall),
		s.Shadow(s.BoxShadow{Y: 4, Blur: 16, Color: s.RGBA(15, 23, 42, 0.18)}))
	size := f.Size()
	field := s.Of(inputStyle, s.Width(220), s.MinWidth(0), s.Height(26), s.FontSize(textCaption), s.Radius(radiusSmall))
	iconBtn := func(icon *ui.SVG, tip string, fn func()) {
		ui.Row().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center),
			s.Radius(radiusSmall), s.Cursor(s.CursorPointer), s.NoShrink(true), s.TextColor(cMuted),
			s.Hover(s.Background(cHover), s.TextColor(cText)), s.Pressed(s.Background(cPressed))).
			Focusable().Role(ui.RoleButton).Label(tip).Tooltip(tip).OnClick(fn).Children(func() {
			ui.Icon(iconSized(icon, 14)).Style(s.FontSize(textBody))
		})
	}
	toggle := func(on *ui.Signal[bool], label, tip string) {
		ui.Button(label).Label(tip).Tooltip(tip).
			Style(s.Padding(2, 6), s.MinHeight(24), s.FontSize(textCaption), s.NoShrink(true),
				s.Radius(radiusSmall), s.TextColor(cMuted),
				s.Checked(s.Background(cSelection), s.TextColor(cAccent), s.BorderColor(cAccent))).
			Checked(on).OnClick(func() { on.Set(!on.Peek()) })
	}
	ui.Row().Style(s.Gap(space2), s.Align(s.Center)).Children(func() {
		in := f.QueryInput(ui.TextInput(f.Query()).Placeholder("查找"))
		in.Label("查找").Style(s.Dynamic(func() s.Attr {
			if f.Invalid().Get() {
				return s.Of(field, s.BorderColor(cRed))
			}
			return field
		}))
		ui.Show(func() bool { return size.Get() > 0 }, func() {
			toggle(f.CaseSensitive(), "Aa", "区分大小写")
			toggle(f.WholeWord(), "ab", "全字匹配")
			toggle(f.Regexp(), ".*", "正则表达式")
			toggle(f.InSelection(), "[ ]", "在选区中查找")
		})
		ui.Show(func() bool { return size.Get() > 1 }, func() {
			ui.Text(f.Status()).Style(muted, s.FontSize(textCaption), s.MinWidth(64)).Role(ui.RoleStatus)
		})
		ui.Show(func() bool { return size.Get() > 0 }, func() {
			iconBtn(iconChevU, "上一个", f.Previous)
			iconBtn(iconChevD, "下一个", f.Next)
		})
		if f.CanReplace() {
			r := f.Replacing()
			ui.Button("替换").Label("替换").Tooltip("替换").
				Style(s.Padding(2, 6), s.MinHeight(24), s.FontSize(textCaption), s.NoShrink(true), s.Radius(radiusSmall)).
				OnClick(func() { r.Set(!r.Peek()) })
		}
		iconBtn(iconClose, "关闭查找", f.Close)
	})
	ui.Show(f.Replacing(), func() {
		ui.Row().Style(s.Gap(space2), s.Align(s.Center)).Children(func() {
			f.ReplacementInput(ui.TextInput(f.Replacement()).Placeholder("替换为")).Label("替换为").Style(field)
			ui.Show(func() bool { return size.Get() > 0 }, func() {
				ui.Button("替换").Style(s.Padding(2, 8), s.MinHeight(24), s.FontSize(textCaption), s.NoShrink(true), s.Radius(radiusSmall)).OnClick(f.Replace)
				ui.Button("全部替换").Style(s.Padding(2, 8), s.MinHeight(24), s.FontSize(textCaption), s.NoShrink(true), s.Radius(radiusSmall)).OnClick(f.ReplaceAll)
			})
		})
	})
}
