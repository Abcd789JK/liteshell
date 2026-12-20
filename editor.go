// 远程文件编辑器：独立窗口，保存写回远程。
// 大文件和二进制不打开；换行风格保留原样，保存失败不丢内容。
package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/textfile"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// openEditor 双击/右键编辑远程文本文件。
func (a *app) openEditor(t *tab, e files.Entry) {
	if t.files == nil || e.IsDir {
		return
	}
	remote := files.Join(t.fileDir, e.Name)
	if e.Size > textfile.MaxSize {
		errorDialog("文件太大",
			fmt.Sprintf("%s 有 %s，超过 2 MB，不在应用内打开，请下载后编辑。",
				e.Name, files.FormatSize(e.Size)))
		return
	}
	go func() {
		defer recoverPanic("编辑")
		data, err := t.files.ReadFile(remote, textfile.MaxSize)
		if err != nil {
			errorDialogRaw("打开失败 "+e.Name, errHuman, err.Error())
			return
		}
		if err := textfile.Check(data); err != nil {
			errorDialogRaw("不能编辑 "+e.Name, errHuman, err.Error())
			return
		}
		ending := textfile.Ending(data)
		mygo.RunOnMain(func() { a.showEditor(t, e.Name, remote, string(data), ending) })
	}()
}

// showEditor 开编辑器窗口，主线程调用。内容按原文进 Buffer，
// Buffer 记住每行换行，保存时 WriteTo 原样写回。
func (a *app) showEditor(t *tab, name, remote, content, ending string) {
	buf := editor.NewBuffer(content)
	buf.SetLanguage(languageFor(name))
	st := &editor.State{Buffer: buf, LineNumbers: editor.LineNumbersOn, KeepScrollbars: true}
	status := ui.NewSignal("已打开")
	closed := &atomic.Bool{}
	ed := &editorWin{alerts: newAlertCenter(), app: a, tab: t, name: name, remote: remote, ending: ending,
		buf: buf, status: status, closed: closed}
	st.OnInput = func(ev editor.InputEvent) bool {
		if ev.Kind == editor.InputKeyDown && ev.Key == ui.KeyS && ev.Mods&ui.Cmd != 0 {
			ed.save(false)
			return true
		}
		return false
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		BackgroundColor: windowBG,
		Title:           name + " — " + remote,
		Width:           900,
		Height:          640,
		Content: ui.View(func() {
			installThemes()
			ui.Column().Style(fill, s.Background(cPanel)).Children(func() {
				ui.Row().Style(bar).Children(func() {
					ui.PrimaryButton("保存").Style(btnPrimary).OnClick(func() { ed.save(false) })
					ui.Text(func() string {
						_ = st.Version() // 跟随编辑刷新未保存标记
						mark := ""
						if buf.Modified() {
							mark = "● 未保存  "
						}
						return mark + remote + endingLabel(ending)
					}).Style(muted, mono, s.FontSize(textCaption), s.Grow(1), s.MaxLines(1))
					ui.Text(func() string { return status.Get() }).Style(muted, s.FontSize(textCaption)).Role(ui.RoleStatus)
				})
				editor.View(st).Style(s.Grow(1), s.Width(s.Fill)).Focus()
			})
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
		go func() {
			defer recoverPanic("编辑")
			switch ed.alerts.ask(&alertReq{kind: alertConfirm, title: "未保存的修改",
				body: name + " 改了还没保存。",
				buttons: []alertButton{{label: "取消"}, {label: "不保存关闭", danger: true},
					{label: "保存并关闭", primary: true}}}) {
			case 1:
				closed.Store(true)
				win.Destroy()
			case 2:
				ed.save(true)
			}
		}()
	})
	win.OnClosed(func() {
		closed.Store(true)
		for i, e := range a.editors {
			if e == ed {
				a.editors = append(a.editors[:i], a.editors[i+1:]...)
				break
			}
		}
	})
	// 标题带未保存标记，定时核对 Modified 变化。
	go func() {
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

func endingLabel(ending string) string {
	if ending == "" {
		return ""
	}
	return "  ·  " + ending
}

type editorWin struct {
	app    *app
	tab    *tab
	win    *mygo.Window
	name   string
	remote string
	ending string
	buf    *editor.Buffer
	status *ui.Signal[string]
	closed *atomic.Bool
	saving atomic.Bool
	alerts *alertCenter
}

// save 写回远程；closeAfter 为真时保存成功后关窗口。失败弹窗，内容保留。
func (ed *editorWin) save(closeAfter bool) {
	if !ed.saving.CompareAndSwap(false, true) {
		return
	}
	// 按原换行风格还原（Buffer 内部是 LF）。
	data := textfile.Restore(ed.buf.String(), ed.ending)
	ed.status.Set("保存中…")
	go func() {
		defer recoverPanic("保存")
		defer ed.saving.Store(false)
		if ed.tab.files == nil {
			ed.alerts.error("保存失败", "连接已断开，内容还在编辑器里，复制出来再处理。")
			mygo.RunOnMain(func() { ed.status.Set("保存失败：连接已断开") })
			return
		}
		id := ed.app.startTransfer(transfers.Upload, ed.name, "内置编辑器", ed.remote, int64(len(data)))
		err := ed.tab.files.WriteFile(ed.remote, data)
		ed.app.finishTransfer(id, err)
		if err != nil {
			ed.alerts.errorRaw("保存失败 "+ed.name, "内容还在编辑器里，没有丢。", err.Error())
			mygo.RunOnMain(func() { ed.status.Set("保存失败") })
			return
		}
		mygo.RunOnMain(func() {
			ed.buf.MarkSaved()
			ed.status.Set("已保存 " + time.Now().Format("15:04:05"))
			if closeAfter {
				ed.closed.Store(true)
				ed.win.Destroy()
			}
		})
		// 刷新 SFTP 列表里的大小/时间。
		ed.app.loadDir(ed.tab, ed.tab.fileDir)
	}()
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
