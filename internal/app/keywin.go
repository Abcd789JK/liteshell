// 密钥管理：登记私钥（只存路径，口令进系统凭据库），连接表单里从这里选。
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Abcd789JK/liteshell/internal/credstore"
	"github.com/Abcd789JK/liteshell/internal/keyfile"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// openKeyWindow 打开（或聚焦）密钥管理窗口，主线程调用。
func (a *app) openKeyWindow() {
	if a.keyWin != nil && !a.keyWin.IsDestroyed() {
		a.keyWin.Focus()
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		BackgroundColor: windowBG,
		Title:           "密钥管理", Width: 760, Height: 480,
		MinWidth: 620, MinHeight: 360,
		Content: ui.View(a.keyWindowView),
	})
	setWindowIcon(win)
	a.keyWin = win
	win.OnClosed(func() {
		if a.alertsKey != nil {
			a.alertsKey.cancelAll()
			a.alertsKey.reset()
		}
		if a.keyWin == win {
			a.keyWin = nil
		}
	})
}

// keyInfoCache 缓存私钥解析结果（类型/指纹），键带文件 mtime+size，
// 原地替换私钥文件后自动失效。
var keyInfoCache = map[string]string{}

func keyInfoText(e store.KeyEntry) string {
	key := e.ID + "|" + e.Path
	fi, statErr := os.Stat(e.Path)
	if statErr == nil {
		key += "|" + fi.ModTime().String() + "|" + fmt.Sprint(fi.Size())
	}
	if v, ok := keyInfoCache[key]; ok {
		return v
	}
	info, err := keyfile.Parse(e.Path, "")
	text := ""
	switch {
	case err == nil:
		text = info.Type + " · " + info.Fingerprint
	case err == keyfile.ErrPassphraseNeeded:
		text = "加密私钥（口令在系统凭据库里）"
	default:
		text = "读不了：" + err.Error()
	}
	if statErr == nil {
		// Stat 失败（文件暂时不在/权限）不缓存：文件回来后下次重解析，
		// 不把一次失败的「读不了」钉死在无 mtime 的键上。
		keyInfoCache[key] = text
	}
	return text
}

func (a *app) keyWindowView() {
	installThemes()
	ui.Column().Style(fill, s.Background(cWindow), s.Padding(space5), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(space1), s.Align(s.Center)).Children(func() {
			always := func() bool { return true }
			a.toolTextBtn(iconPlus, "新建密钥", always, func() {
				a.fKeyName.Set("")
				a.fKeyFile.Set("")
				a.fKeyPass.Set("")
				a.keyFormOpen.Set(true)
			})
			a.toolTextBtn(iconTrash, "删除登记",
				func() bool { return a.keySel.Get() != "" },
				func() {
					a.keyDelID = a.keySel.Peek()
					a.keyDelOpen.Set(true)
				})
			ui.Spacer()
			ui.Text("口令存系统凭据库").
				Style(muted, s.FontSize(textCaption))
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Background(cPanel),
			s.BorderWidth(1), s.BorderColor(cBorder), s.Radius(radiusPanel)).Children(func() {
			// 整表空时藏表头，和连接管理一致；有数据才出列名。
			ui.Show(func() bool { a.keyVer.Get(); return len(a.cfg.Keys) > 0 }, func() {
				// 内缩圆角表头；margin+padding 与行 padding 对齐，列不错位。
				ui.Row().Style(s.Height(22), s.Margin(space2, space2, 0, space2),
					s.Padding(0, 8, 0, 8), gutterRight(a.keyScroll, 8), s.Gap(space4), s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0), s.BorderColor(cDivider)).Children(func() {
					head := s.Of(s.FontSize(textCaption), s.TextColor(cMuted))
					ui.Text("名称").Style(head, s.Width(160), s.Padding(0, 0, 0, 23))
					ui.Text("类型 / 指纹").Style(head, s.Grow(1), s.Basis(0), s.MinWidth(200))
					ui.Text("路径").Style(head, s.Grow(1), s.Basis(0), s.MinWidth(160))
				})
			})
			ui.ScrollView().ScrollbarStyle(thinScrollbar).KeepScrollbars(true).TrackScroll(a.keyScroll).Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
				ui.Column().Style(s.Gap(0), s.Padding(4, 0, 4, 0), gutterRight(a.keyScroll, 0)).Children(func() {
					ui.Dynamic(a.keyRows)
				})
			})
		})
	})
	a.keyFormDialog()
	a.alertsKey.mount()
	alertDialog(a.keyDelOpen, "删除这个密钥登记？",
		func() string {
			e := a.cfg.FindKey(a.keyDelID)
			if e == nil {
				return ""
			}
			used := 0
			for _, c := range a.cfg.Connections {
				if c.KeyID == e.ID {
					used++
				}
			}
			msg := "只删登记和系统凭据库里的口令，不删私钥文件「" + e.Path + "」。"
			if used > 0 {
				msg += fmt.Sprintf("\n有 %d 条连接在用它，删后它们连不上，要重新选密钥。", used)
			}
			return msg
		},
		ui.AlertButton{Label: "取消"},
		ui.AlertButton{Label: "删除登记", Destructive: true, OnClick: a.doDeleteKey})
}

func (a *app) keyRows() {
	a.keyVer.Get()
	if len(a.cfg.Keys) == 0 {
		emptyState(iconKey, "还没有登记的密钥", "", func() {
			ui.PrimaryButton("＋ 新建密钥").Style(btnPrimary).OnClick(func() {
				a.fKeyName.Set("")
				a.fKeyFile.Set("")
				a.fKeyPass.Set("")
				a.keyFormOpen.Set(true)
			})
		})
		return
	}
	for i, e := range a.cfg.Keys {
		e := e
		alt := i%2 == 1
		ui.Row().Style(s.Dynamic(func() s.Attr {
			base := s.Of(s.Direction(s.Horizontal), s.Height(a.rowH()), s.Padding(0, space5),
				s.Gap(space4), s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.BorderWidth(1), s.BorderColor(s.Transparent),
				s.Hover(s.Background(cHover)), s.Pressed(s.Background(cPressed)))
			_ = alt
			if a.keySel.Get() == e.ID {
				return s.Of(base, s.Background(cSelection), s.Hover(s.Background(cSelectionHover)), s.Pressed(s.Background(cSelectionHover)))
			}
			return base
		})).Focusable().Role(ui.RoleButton).Label(e.Name).Checked(a.keySel.Get() == e.ID).
			OnClick(func() { a.keySel.Set(e.ID) }).
			ContextMenu(func(m *ui.Menu) {
				menuStyle(m)
				m.Item("删除登记").Icon(miTrash).Danger().OnClick(func() {
					a.keyDelID = e.ID
					a.keyDelOpen.Set(true)
				})
			}).
			Children(func() {
				// 图标和名称包进表头同宽的列，后面列不错位。
				ui.Row().Style(s.Width(160), s.Gap(space4), s.Align(s.Center)).Children(func() {
					ui.Icon(iconSized(iconKey, 15)).Style(s.FontSize(textTitle), s.TextColor(cMuted))
					ui.Text(e.Name).Style(s.FontSize(textBody),
						s.TextColor(cText), s.Grow(1), s.MinWidth(0), s.MaxLines(1)).TooltipTruncated().Description(e.Name)
				})
				ui.Text(keyInfoText(e)).Style(mono, s.FontSize(textCaption), s.TextColor(cMuted),
					s.Grow(1), s.Basis(0), s.MinWidth(200), s.MaxLines(1)).TooltipTruncated().Description(keyInfoText(e))
				ui.Text(e.Path).Style(mono, s.FontSize(textCaption), s.TextColor(cMuted),
					s.Grow(1), s.Basis(0), s.MinWidth(160), s.MaxLines(1)).TooltipTruncated().Description(e.Path)
			})
	}
}

func (a *app) keyFormDialog() {
	ui.Dialog(a.keyFormOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgL))
		a.dlgHeader("新建密钥", "", func() { a.keyFormOpen.Set(false) })
		dlgField("名称", func() {
			ui.TextInput(a.fKeyName).Placeholder("主密钥").Label("密钥名称").
				Style(inputStyle, s.Grow(1), s.MinWidth(0)).AutoFocus()
		})
		dlgField("私钥文件", func() {
			ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
				ui.TextInput(a.fKeyFile).Placeholder("私钥文件路径").Label("私钥文件").
					Style(inputStyle, s.Grow(1), s.MinWidth(0), mono)
				ui.Button("选择…").Style(btn, s.Width(96), s.Padding(0), s.NoShrink(true)).OnClick(func() {
					parent := a.keyWin
					if parent == nil {
						parent = a.win
					}
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
						Parent: parent, Title: "选私钥文件"})
					if err == nil && len(paths) > 0 {
						a.fKeyFile.Set(paths[0])
						if strings.TrimSpace(a.fKeyName.Peek()) == "" {
							a.fKeyName.Set(filepath.Base(paths[0]))
						}
					}
				})
			})
		})
		dlgField("口令", func() {
			ui.TextInput(a.fKeyPass).Password(true).
				Placeholder("没口令留空").Label("私钥口令").
				Style(inputStyle, s.Grow(1), s.MinWidth(0))
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).OnClick(func() { a.keyFormOpen.Set(false) })
			ui.PrimaryButton("登记").Style(dlgBtnPrimary).OnClick(a.saveKeyForm)
		})
	})
}

// saveKeyForm 先解析验证私钥（口令错/不是私钥直接报错），再登记。
func (a *app) saveKeyForm() {
	name := strings.TrimSpace(a.fKeyName.Peek())
	path := strings.TrimSpace(a.fKeyFile.Peek())
	pass := a.fKeyPass.Peek()
	if name == "" {
		name = filepath.Base(path)
	}
	if path == "" {
		a.alertsKey.error("还没选私钥文件", "选一个私钥文件再登记。")
		return
	}
	if _, err := keyfile.Parse(path, pass); err != nil {
		a.alertsKey.error("这把私钥登记不了", err.Error()+"。")
		return
	}
	id, err := store.NewID()
	if err != nil {
		a.alertsKey.errorRaw("生成 ID 失败", errHuman, err.Error())
		return
	}
	entry := store.KeyEntry{ID: id, Name: name, Path: path}
	snap := a.cfgSnapshot()
	if err := a.cfg.AddKey(entry); err != nil {
		a.alertsKey.error("登记不了", err.Error()+"。")
		return
	}
	passDegraded := false
	var passErr error
	if pass != "" {
		if err := credstore.SetKeyPassphrase(id, pass); err != nil {
			// 凭据库不可用：登记照存，口令不存，连接时手输。
			passDegraded, passErr = true, err
		}
	}
	if !a.saveCfgOrRestore(snap) {
		_ = credstore.DeleteKeyPassphrase(id)
		return
	}
	a.keySel.Set(id)
	a.fKeyPass.Set("")
	a.keyFormOpen.Set(false)
	if passDegraded {
		a.alertsKey.errorRaw("口令没存进系统凭据库",
			"密钥已登记。系统凭据库不可用（Linux 需要 gnome-keyring 或 kwallet 这类 Secret Service），口令没有保存、也不会写进文件；每次连接时会让你手输。",
			passErr.Error())
	}
}

// doDeleteKey 只删登记和口令条目，不动私钥文件。
func (a *app) doDeleteKey() {
	id := a.keyDelID
	a.keyDelID = ""
	if id == "" {
		return
	}
	snap := a.cfgSnapshot()
	if _, ok := a.cfg.DeleteKey(id); !ok {
		return
	}
	if !a.saveCfgOrRestore(snap) {
		return
	}
	if err := credstore.DeleteKeyPassphrase(id); err != nil {
		a.alertsKey.errorRaw("凭据库口令条目没删掉", errHuman, err.Error())
	}
	for k := range keyInfoCache {
		if strings.HasPrefix(k, id+"|") {
			delete(keyInfoCache, k)
		}
	}
	if a.keySel.Peek() == id {
		a.keySel.Set("")
	}
}
