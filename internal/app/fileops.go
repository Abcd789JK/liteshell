// 文件右键菜单与远程操作：目录树菜单、文件菜单选中/未选中两态、
// 打包传输、复制粘贴、快速删除。命令拼装在 internal/files/ops.go。
package app

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// fileTarget 右键作用的一项：所在目录 + 条目本身。
type fileTarget struct {
	e   files.Entry
	dir string
}

func (ft fileTarget) path() string { return files.Join(ft.dir, ft.e.Name) }

// menuAdd 加一项菜单，enabled 为假置灰，返回项供挂危险色。菜单不标注快捷键。
func menuAdd(m *ui.Menu, label string, enabled bool, fn func()) *ui.MenuItem {
	return menuAddIcon(m, label, nil, enabled, fn)
}

func menuAddIcon(m *ui.Menu, label string, icon *mygo.MenuIcon, enabled bool, fn func()) *ui.MenuItem {
	item := m.Item(label)
	if icon != nil {
		item.Icon(icon)
	}
	if !enabled {
		item.Disabled(true)
	}
	item.OnClick(fn)
	return item
}

// fileMenu 文件行右键：选中态，作用于这一行（不依赖之前的选中）。
func (a *app) fileMenu(m *ui.Menu, e files.Entry) {
	t := a.active()
	if t == nil {
		return
	}
	a.fileSel.Set(e.Name)
	a.fileOpsMenu(m, &fileTarget{e: e, dir: t.fileDir})
}

// fileBlankMenu 空白处右键：未选中态，作用于选中项的操作全置灰。
func (a *app) fileBlankMenu(m *ui.Menu) {
	a.fileOpsMenu(m, nil)
}

// fileOpsMenu 文件菜单两态共用一份结构，ft 为空即未选中。
func (a *app) fileOpsMenu(m *ui.Menu, ft *fileTarget) {
	menuStyle(m)
	t := a.active()
	ready := a.fileReady.Peek() && t != nil && t.filesClient() != nil
	sel := ready && ft != nil
	isDir := ft != nil && ft.e.IsDir
	dir := ""
	if t != nil {
		dir = t.fileDir
	}

	menuAddIcon(m, "刷新", miRefresh, ready, a.refreshFiles)
	if ft == nil {
		canBack := ready && t.fileHist.CanBack()
		canForward := ready && t.fileHist.CanForward()
		menuAddIcon(m, "后退", miBack, canBack, func() { a.navHistory(true) })
		menuAddIcon(m, "前进", miForward, canForward, func() { a.navHistory(false) })
	}
	m.Separator()
	menuAddIcon(m, "打开", miOpen, sel, func() { a.openEntry(ft.e) })
	menuAddIcon(m, "编辑", miEdit, sel && !isDir, func() { a.openEditor(t, ft.e) })
	m.Separator()
	menuAddIcon(m, "复制", miCopy, sel, func() { a.copyEntry(t, *ft) })
	menuAddIcon(m, "粘贴", miPaste, ready && a.canPaste(t), func() { a.pasteEntry(t, dir) })
	if ft == nil {
		menuAddIcon(m, "复制当前目录路径", miCopy, ready, func() { a.copyPath(dir) })
	} else {
		menuAddIcon(m, "复制路径", miCopy, sel, func() { a.copyPath(ft.path()) })
	}
	m.Separator()
	menuAddIcon(m, "下载", miDownload, sel, func() {
		a.downloadRemote(t, ft.path(), ft.e.Name, ft.e.IsDir, ft.e.Size)
	})
	menuAddIcon(m, "上传文件…", miUpload, ready, func() { a.uploadFilesTo(dir) })
	menuAddIcon(m, "上传文件夹…", miUpload, ready, func() { a.uploadDirTo(dir) })
	m.Separator()
	pack := m.Submenu("打包传输", func(sub *ui.Menu) {
		menuStyle(sub)
		menuAddIcon(sub, "打包下载", miPackage, sel, func() { a.packDownload(t, *ft) })
		menuAddIcon(sub, "打包上传文件夹…", miPackage, ready, func() { a.packUploadDir(t, dir) })
		menuAddIcon(sub, "打包上传压缩包…", miPackage, ready, func() { a.packUploadArchive(t, dir) })
	})
	if !ready {
		pack.Disabled(true)
	}
	m.Separator()
	menuAddIcon(m, "新建文件", miNewFile, ready, func() { a.openNameIn(t, "newfile", "", dir) })
	menuAddIcon(m, "新建文件夹", miNewDir, ready, func() { a.openNameIn(t, "mkdir", "", dir) })
	m.Separator()
	menuAddIcon(m, "重命名", miEdit, sel, func() { a.openNameIn(t, "rename", ft.e.Name, ft.dir) })
	menuAddIcon(m, "删除", miTrash, sel, func() { a.askDelete(t, ft.e, ft.dir) }).Danger()
	menuAddIcon(m, "快速删除（rm 命令）", miTrash, sel, func() { a.askRm(t, ft.path()) }).Danger()
	m.Separator()
	menuAddIcon(m, "修改权限", miLock, sel && ft.e.Mode&os.ModeSymlink == 0, func() { a.openChmodIn(t, ft.e, ft.dir) })
}

// treeMenu 目录树右键：作用于右键的目录，右键同时选中它（高亮，
// 不跳转）。根目录重命名/删除/快速删除置灰。
func (a *app) treeMenu(m *ui.Menu, t *tab, dir string) {
	menuStyle(m)
	a.treeSel = dir
	if a.treeCursor != nil {
		a.treeCursor.Set(dir)
	}
	a.treeVer.Set(a.treeVer.Peek() + 1)
	ready := t != nil && t.filesClient() != nil
	root := dir == "/"
	parent, name := files.Parent(dir), path.Base(dir)

	menuAddIcon(m, "刷新", miRefresh, ready, func() {
		if fc := t.filesClient(); fc != nil {
			fc.Invalidate(dir)
		}
		if t.tree != nil {
			t.tree.Invalidate(dir)
			a.loadTreeChildren(t, dir)
		}
		if t.fileDir == dir {
			a.loadDir(t, dir)
		}
	})
	m.Separator()
	menuAddIcon(m, "新建文件夹", miNewDir, ready, func() { a.openNameIn(t, "mkdir", "", dir) })
	menuAddIcon(m, "重命名", miEdit, ready && !root, func() { a.openNameIn(t, "rename", name, parent) })
	menuAddIcon(m, "删除", miTrash, ready && !root, func() {
		a.askDelete(t, files.Entry{Name: name, IsDir: true}, parent)
	}).Danger()
	menuAddIcon(m, "快速删除（rm 命令）", miTrash, ready && !root, func() { a.askRm(t, dir) }).Danger()
	m.Separator()
	menuAddIcon(m, "复制路径", miCopy, ready, func() { a.copyPath(dir) })
	m.Separator()
	menuAddIcon(m, "下载", miDownload, ready, func() {
		a.downloadRemote(t, dir, name, true, 0)
	})
	upload := m.Submenu("上传", func(sub *ui.Menu) {
		menuStyle(sub)
		menuAddIcon(sub, "上传文件…", miUpload, ready, func() { a.uploadFilesTo(dir) })
		menuAddIcon(sub, "上传文件夹…", miUpload, ready, func() { a.uploadDirTo(dir) })
	})
	if !ready {
		upload.Disabled(true)
	}
	m.Separator()
	menuAddIcon(m, "修改权限", miLock, ready && !root, func() { a.openChmodPath(t, dir) })
}

// askDelete 普通删除确认，dir 为目标所在目录。
// 弹窗绑定打开时的标签与代数，确认时切了标签/重连不删错会话。
func (a *app) askDelete(t *tab, e files.Entry, dir string) {
	a.delTarget, a.delDir = e, dir
	a.delTab, a.delGen = t, t.snapshot().gen
	a.delFileOpen.Set(true)
}

// afterRemove 删除/快速删除后刷新：当前目录被删了就退回上级，
// 目录树失效重列。
func (a *app) afterRemove(t *tab, removed string) {
	if t.tree != nil {
		t.tree.Invalidate(files.Parent(removed))
		a.loadTreeChildren(t, files.Parent(removed))
	}
	if t.fileDir == removed || strings.HasPrefix(t.fileDir, removed+"/") {
		a.loadDir(t, files.Parent(removed))
	} else {
		a.loadDirMode(t, "", navFresh)
	}
}

// askRm 快速删除入口：系统关键目录直接拒绝，其余弹确认。
// 弹窗绑定打开时的标签与代数。
func (a *app) askRm(t *tab, p string) {
	if files.IsProtectedPath(p) {
		errorDialog("不能快速删除 "+p,
			p+" 是系统关键目录，快速删除拒绝执行。要删里面的东西，进目录里选具体的删。")
		return
	}
	a.rmPath = p
	a.rmTab, a.rmGen = t, t.snapshot().gen
	a.rmOpen.Set(true)
}

func (a *app) rmDialog() {
	ui.Dialog(a.rmOpen, func(panel ui.Element) {
		panel.Style(dlgPanel, s.Width(dlgM))
		ui.Text("快速删除？").Style(dlgTitle)
		ui.Text(func() string {
			return "将执行 rm -rf -- '" + a.rmPath + "'，整个删掉不可恢复。"
		})
		dlgFooter(func() {
			ui.Button("取消").Style(dlgBtn).AutoFocus().OnClick(func() { a.rmOpen.Set(false) })
			ui.Button("快速删除").Style(dlgBtnDanger).OnClick(func() {
				a.rmOpen.Set(false)
				t, gen, p := a.rmTab, a.rmGen, a.rmPath
				if !a.intentCurrent(t, gen) {
					errorDialog("操作已取消", staleIntentMsg)
					return
				}
				snap := t.snapshot()
				// 启动 goroutine 前原子取+登记；拿不到 SFTP 客户端
				// 就拒绝执行（fail-closed），不跳过真实路径检查。
				fc, release := t.filesClientForAcquire(snap)
				if fc == nil {
					release()
					errorDialog("不能快速删除 "+p, "文件连接不可用，真实路径没查清，快速删除拒绝执行。刷新后再试。")
					return
				}
				ctx, done := a.startOneOff(t, gen) // 断开/关标签/关窗可取消，不再无上限挂住
				ctx, cancel := context.WithTimeout(ctx, remoteOpTimeout)
				go func() {
					defer recoverPanic("快速删除")
					defer done()
					defer cancel()
					defer release()
					// 中间链接可把非保护字符串指到系统目录，执行前解析真实路径再查；
					// 解析失败/超时一律拒绝，不拿原路径赌。
					var real string
					rerr := t.runFilesOpTimeout(fc, release, 30*time.Second, func() error {
						var err error
						real, err = fc.ResolveRemotePathErr(p)
						return err
					})
					if rerr != nil {
						a.onMainIfCurrent(t, snap, func() {
							errorDialogRaw("不能快速删除 "+p, "真实路径没查清，快速删除拒绝执行。刷新后再试。", rerr.Error())
						})
						return
					}
					if files.IsProtectedPath(real) {
						a.onMainIfCurrent(t, snap, func() {
							errorDialog("不能快速删除 "+p, p+" 实际指向系统关键目录 "+real+"，快速删除拒绝执行。")
						})
						return
					}
					// 与上传/编辑器保存同门，原路径与真实路径一次登记。
					gateRelease, gerr := a.acquireRemoteGate(ctx, sessIdentity(snap), p, real)
					if gerr != nil {
						if !isCancelErr(gerr) {
							a.onMainIfCurrent(t, snap, func() {
								errorDialogRaw("快速删除失败", "同一目标有传输或操作在进行，等它完成再试。", gerr.Error())
							})
						}
						return
					}
					defer gateRelease()
					out, err := snap.sess.RunCtx(ctx, files.RmCmd(p))
					a.onMainIfCurrent(t, snap, func() {
						if err != nil && !isCancelErr(err) {
							errorDialogRaw("快速删除失败", errHuman, strings.TrimSpace(out+"\n"+err.Error()))
						}
						a.afterRemove(t, p)
					})
				}()
			})
		})
	})
}

// copyEntry 记住要复制的远程路径，粘贴时服务器内 cp。
func (a *app) copyEntry(t *tab, ft fileTarget) {
	a.fileClipTab, a.fileClipGen, a.fileClipPath = t, t.snapshot().gen, ft.path()
	a.fileClipName, a.fileClipIsDir = ft.e.Name, ft.e.IsDir
	mygo.NewNotification(mygo.NotificationOptions{
		Title: "已复制 " + ft.e.Name, Body: "到目标目录右键粘贴",
	}).Show()
}

func (a *app) canPaste(t *tab) bool {
	return t != nil && a.fileClipTab == t && a.fileClipPath != "" &&
		a.fileClipGen == t.snapshot().gen // 重连后不把旧机器路径粘到新会话
}

// pasteEntry 把复制的项粘到 dir，重名自动加「副本」。
func (a *app) pasteEntry(t *tab, dir string) {
	snap := t.snapshot()
	sess := snap.sess
	if a.fileClipTab == t && a.fileClipPath != "" && a.fileClipGen != snap.gen {
		errorDialog("不能粘贴", staleIntentMsg)
		return
	}
	if !a.canPaste(t) {
		return
	}
	src, name, isDir := a.fileClipPath, a.fileClipName, a.fileClipIsDir
	if isDir && (dir == src || strings.HasPrefix(dir, src+"/")) {
		errorDialog("不能粘贴", "不能把文件夹粘贴到它自己里面。")
		return
	}
	// 启动 goroutine 前原子取+登记，毒化抢关不关掉刚取到的客户端。
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil || sess == nil {
		release()
		errorDialog("不能粘贴", "连接已断开，重新连接后再粘贴。")
		return
	}
	ctx, done := a.startOneOff(t, snap.gen)                  // 断开/关标签/关窗可取消
	ctx, cancel := context.WithTimeout(ctx, remoteOpTimeout) // cp 整体上限
	go func() {
		defer recoverPanic("粘贴")
		defer done()
		defer cancel()
		defer release()
		fail := func(title, body string) {
			a.onMainIfCurrent(t, snap, func() { errorDialog(title, body) })
		}
		// 经符号链接别名把目录粘进自身：先解析真实路径再比前缀。
		if isDir && sess != nil {
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			out, err := sess.RunCtx(rctx, "readlink -f -- "+files.ShellQuote(src)+
				"; readlink -f -- "+files.ShellQuote(dir))
			cancel()
			// 查不清真实路径就拒绝（fail-closed），不放行粘进自身。
			rs, rd, ok := parseReadlinkPair(out)
			if err != nil || !ok {
				if ctx.Err() == nil {
					fail("不能粘贴", "源和目标的真实路径没查清，为防把文件夹粘进它自己里面已取消。刷新后再试。")
				}
				return
			}
			if rd == rs || strings.HasPrefix(rd, rs+"/") {
				fail("不能粘贴", "不能把文件夹粘贴到它自己里面。")
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		clear := true
		dstName := files.PasteName(name, func(n string) bool {
			ok, c := existsTimeout(t, ctx, fc, release, files.Join(dir, n), 10*time.Second)
			if !c {
				clear = false
			}
			return ok
		})
		dst := files.Join(dir, dstName)
		exists, c := existsTimeout(t, ctx, fc, release, dst, 10*time.Second)
		if !clear || !c {
			fail("不能粘贴", "目标是否存在没查清，刷新后再粘贴。")
			return
		}
		if exists {
			fail("不能粘贴", dst+" 已存在，刷新后再粘贴。")
			return
		}
		out, err := sess.RunCtx(ctx, files.CopyCmd(src, dst))
		fc.Invalidate(dir)
		a.onMainIfCurrent(t, snap, func() {
			if err != nil {
				if ctx.Err() != nil && !isCancelErr(ctx.Err()) {
					errorDialogRaw("粘贴失败 "+name, "粘贴超时，已取消，请刷新确认结果。", strings.TrimSpace(out+"\n"+err.Error()))
				} else if !isCancelErr(err) {
					errorDialogRaw("粘贴失败 "+name, errHuman, strings.TrimSpace(out+"\n"+err.Error()))
				}
				return
			}
			a.loadDirMode(t, "", navFresh)
		})
	}()
}

// parseReadlinkPair 解析两行 readlink 输出；行数不是 2（路径含换行等）
// 一律不认，调用方 fail-closed。
func parseReadlinkPair(out string) (string, string, bool) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		return "", "", false
	}
	rs, rd := strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
	if rs == "" || rd == "" {
		return "", "", false
	}
	return rs, rd, true
}

// fileKey 文件列表快捷键：F2 重命名、Delete 删除、Ctrl+C/V 复制粘贴。
// 只挂在文件表上，终端和输入框不受影响。
func (a *app) fileKey(ev ui.KeyEvent) bool {
	t, e, ok := a.selectedEntry()
	if t == nil || !a.fileReady.Peek() {
		return false
	}
	switch {
	case ev.Key == ui.KeyF2 && ev.Mods == 0 && ok:
		a.openNameIn(t, "rename", e.Name, t.fileDir)
	case ev.Key == ui.KeyDelete && ev.Mods == 0 && ok:
		a.askDelete(t, e, t.fileDir)
	case ev.Key == ui.KeyC && ev.Mods&ui.Ctrl != 0 && ok:
		a.copyEntry(t, fileTarget{e: e, dir: t.fileDir})
	case ev.Key == ui.KeyV && ev.Mods&ui.Ctrl != 0 && a.canPaste(t):
		a.pasteEntry(t, t.fileDir)
	default:
		return false
	}
	return true
}

// remoteTmp 服务器临时包路径，随机后缀防撞名。
func remoteTmp() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "/tmp/.liteshell-" + hex.EncodeToString(b[:]) + ".tar.gz"
}

// noTarError 输出里有没 tar 标记时换成人话。
func packError(verb, out string, err error) error {
	if strings.Contains(out, files.NoTarMarker) {
		return fmt.Errorf("服务器上没有 tar，没法%s。装上 tar，或用普通上传/下载。", verb)
	}
	msg := strings.TrimSpace(out)
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("%s", msg)
}

// packDownload 服务器打包成 tar.gz 后下载，传完清理临时包。
func (a *app) packDownload(t *tab, ft fileTarget) {
	snap := t.snapshot() // 意图产生时捕获，弹窗期间重连不落到新会话
	if t.filesClientFor(snap) == nil || snap.sess == nil {
		return
	}
	name := files.SafeLocalName(ft.e.Name) + ".tar.gz"
	go func() {
		defer recoverPanic("打包下载")
		local := ""
		if dd := a.getSettings().DownloadDir; dd != "" {
			if err := os.MkdirAll(dd, 0o755); err != nil {
				errorDialogRaw("下载目录建不了", errHuman, err.Error())
				return
			}
			local = filepath.Join(dd, name)
		} else {
			var err error
			local, err = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent: a.win, Title: "打包下载到", DefaultPath: name,
			})
			if err != nil || local == "" {
				return
			}
		}
		if li, err := os.Lstat(local); err == nil {
			if li.IsDir() || (!li.Mode().IsRegular() && li.Mode()&os.ModeSymlink == 0) {
				errorDialog("不能覆盖", local+" 不是普通文件，拒绝覆盖。")
				return
			}
			if !a.confirm("覆盖本地文件？", local+" 已存在，覆盖它？", "覆盖") {
				return
			}
		} else if !os.IsNotExist(err) {
			errorDialogRaw("检查本地目标失败", local+" 是否存在没查清，为防误覆盖已取消。", err.Error())
			return
		}
		tmp := remoteTmp()
		a.queueTransfer(t, snap.gen, transfers.Download, name, local, ft.path(), 0,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				out, err := sess.RunCtx(ctx, files.TarPackCmd(ft.dir, ft.e.Name, tmp))
				if err != nil {
					if ctx.Err() != nil {
						removeTmpTimeout(t, fc, tmp)
						return ctx.Err()
					}
					removeTmpTimeout(t, fc, tmp)
					return packError("打包下载", out, err)
				}
				defer removeTmpTimeout(t, fc, tmp)
				return fc.DownloadCtx(ctx, tmp, local, a.progress(t, "打包下载 "+name, id), a.transferNote(id))
			},
			func(err error) { transferDoneDialog("打包下载失败 "+ft.e.Name, err) })
	}()
}

// packUploadDir 本地文件夹先打成 tar.gz，上传后服务器解压到 dir。
func (a *app) packUploadDir(t *tab, dir string) {
	snap := t.snapshot() // 意图产生时捕获，选文件夹/确认期间重连不落到新会话
	if t.filesClientFor(snap) == nil || snap.sess == nil {
		return
	}
	go func() {
		defer recoverPanic("打包上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要打包上传的文件夹", Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		local := paths[0]
		name := filepath.Base(local)
		fc, release := t.filesClientForAcquire(snap)
		if fc == nil || !a.intentCurrent(t, snap.gen) {
			release()
			errorDialog("操作已取消", staleIntentMsg)
			return
		}
		defer release()
		exists, clear := existsTimeout(t, context.Background(), fc, release, files.Join(dir, name), 10*time.Second)
		if !clear {
			errorDialog("检查远程文件夹失败", files.Join(dir, name)+" 是否存在没查清，为防误覆盖已取消。")
			return
		}
		if exists &&
			!a.confirm("覆盖远程文件夹？",
				files.Join(dir, name)+" 已存在，解压会覆盖同名文件，继续？", "覆盖") {
			return
		}
		a.queueTransfer(t, snap.gen, transfers.Upload, name+".tar.gz", local, dir, 0,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				archive, err := tarLocalDirCtx(ctx, local)
				if err != nil {
					return err
				}
				defer os.Remove(archive)
				return a.uploadAndExtract(ctx, t, fc, sess, archive, dir, id)
			},
			func(err error) {
				transferDoneDialog("打包上传失败 "+name, err)
				a.onMainIfCurrent(t, snap, func() { a.loadDirMode(t, "", navFresh) })
			})
	}()
}

// packUploadArchive 本地选现成压缩包，上传后服务器解压到 dir。
func (a *app) packUploadArchive(t *tab, dir string) {
	snap := t.snapshot() // 意图产生时捕获，选包/确认期间重连不落到新会话
	if t.filesClientFor(snap) == nil || snap.sess == nil {
		return
	}
	go func() {
		defer recoverPanic("打包上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要上传解压的压缩包（tar.gz/tgz/tar）",
		})
		if err != nil || len(paths) == 0 {
			return
		}
		local := paths[0]
		name := filepath.Base(local)
		if !files.IsArchiveName(name) {
			errorDialog("不是能解的压缩包", name+" 不是 tar.gz/tgz/tar，换一个，或用普通上传。")
			return
		}
		if err := checkArchiveEntries(local); err != nil {
			errorDialog("压缩包不安全", err.Error())
			return
		}
		if !a.confirm("解压到 "+dir+"？", "压缩包里的文件会解到 "+dir+"，同名文件会被覆盖，继续？", "解压") {
			return
		}
		var size int64
		if info, err := os.Stat(local); err == nil {
			size = info.Size()
		}
		a.queueTransfer(t, snap.gen, transfers.Upload, name, local, dir, size,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				// 排队期间原包可能被换：执行时先复制快照再检查快照，
				// 上传的正是检查过的那份（重试也重新快照+检查）。
				snapshot, err := snapshotArchive(ctx, local)
				if err != nil {
					return err
				}
				defer os.Remove(snapshot)
				if err := checkArchiveEntries(snapshot); err != nil {
					return err
				}
				return a.uploadAndExtract(ctx, t, fc, sess, snapshot, dir, id)
			},
			func(err error) {
				transferDoneDialog("打包上传失败 "+name, err)
				a.onMainIfCurrent(t, snap, func() { a.loadDirMode(t, "", navFresh) })
			})
	}()
}

// snapshotArchive 把压缩包复制成 0600 临时快照，防检查后被换。
func snapshotArchive(ctx context.Context, local string) (string, error) {
	if li, err := os.Stat(local); err != nil {
		return "", err
	} else if !li.Mode().IsRegular() {
		return "", fmt.Errorf("%s 不是普通文件", local)
	}
	src, err := os.Open(local)
	if err != nil {
		return "", err
	}
	defer src.Close()
	if fi, err := src.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s 不是普通文件", local)
	}
	f, err := os.CreateTemp("", "liteshell-archive-*.tar.gz")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	if _, err := io.Copy(f, &ctxReader{ctx: ctx, r: src}); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// uploadAndExtract 上传压缩包到服务器临时路径并解压，临时包必清理。
// 解压阶段取消：记录按取消走，远程命令跑完后后台清理临时包。
func (a *app) uploadAndExtract(ctx context.Context, t *tab, fc *files.Client, sess *sshconn.Session, archive, dir string, id int64) error {
	if fc == nil || sess == nil {
		return fmt.Errorf("连接已断开")
	}
	tmp := remoteTmp()
	if err := fc.UploadCtx(ctx, archive, tmp, a.progress(t, "打包上传", id), a.transferNote(id)); err != nil {
		removeTmpTimeout(t, fc, tmp)
		return err
	}
	if err := ctx.Err(); err != nil {
		removeTmpTimeout(t, fc, tmp)
		return err
	}
	var tb [6]byte
	_, _ = rand.Read(tb[:])
	token := hex.EncodeToString(tb[:])
	gz, err := archiveIsGzip(archive)
	if err != nil {
		removeTmpTimeout(t, fc, tmp)
		return err
	}
	out, err := sess.RunCtx(ctx, files.TarExtractCmdToken(dir, tmp, token, gz))
	if ctx.Err() != nil {
		// 尽量清远程 staging/merge/临时包（关通道可能已杀 tar，
		// 清理命令再兜底；会话已死则清不掉，staging 是随机名目录）。
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = sess.RunCtx(cctx, files.TarCleanupCmd(dir, tmp, token))
		cancel()
		removeTmpTimeout(t, fc, tmp)
		fc.Invalidate(dir)
		return ctx.Err()
	}
	defer removeTmpTimeout(t, fc, tmp)
	fc.Invalidate(dir)
	if err != nil {
		return packError("打包上传", out, err)
	}
	return nil
}

// tarLocalDir 把本地文件夹打成临时 tar.gz，返回路径（调用方删）。
func tarLocalDir(local string) (string, error) {
	return tarLocalDirCtx(context.Background(), local)
}

// tarLocalDirCtx 同 tarLocalDir，ctx 取消时在遍历与拷贝途中停下并删临时包。
func tarLocalDirCtx(ctx context.Context, local string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "liteshell-*.tar.gz")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	base := filepath.Dir(local)
	count := 0
	err = filepath.WalkDir(local, func(p string, d os.DirEntry, err error) error {
		count++
		if count > maxArchiveEntries {
			return fmt.Errorf("文件夹条目太多（超过 %d 项），拒绝打包", maxArchiveEntries)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		linkname := ""
		if info.Mode()&os.ModeSymlink != 0 {
			linkname, err = os.Readlink(p)
			if err != nil {
				return err
			}
			// 与现成包同一口径：绝对/越界链接拒绝，不打进包。
			if unsafeArchivePath(linkname) {
				return fmt.Errorf("%s 是指向包外的链接，拒绝打包", p)
			}
		} else if !d.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("%s 是特殊文件，拒绝打包", p)
		}
		hdr, err := tar.FileInfoHeader(info, linkname)
		if err != nil {
			return err
		}
		// 本地生成包统一剥特殊位与 owner，解压侧不落特权文件。
		hdr.Mode &= 0o777
		hdr.Uid, hdr.Gid = 0, 0
		hdr.Uname, hdr.Gname = "", ""
		hdr.Name = filepath.ToSlash(rel)
		if d.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, &ctxReader{ctx: ctx, r: src})
		src.Close()
		return err
	})
	if err == nil {
		err = tw.Close()
	} else {
		tw.Close()
	}
	if err == nil {
		err = gz.Close()
	} else {
		gz.Close()
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	// 生成包也过同一套检查再上传解压。
	if err := checkArchiveEntries(f.Name()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// ctxReader 拷贝大文件时每块查取消，不等整文件拷完。
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// unsafeArchivePath 路径是不是绝对路径或含 .. 段。
func unsafeArchivePath(p string) bool {
	p = strings.ReplaceAll(p, `\`, "/")
	if p == "" || strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':') {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// 归档扫描上限：条目数与解压后总大小，超了报错（防 gzip 炸弹撑爆）。
var (
	maxArchiveEntries = 200000
	maxArchiveBytes   = int64(16 << 30)
)

// archiveIsGzip 按魔数判 gzip，不看后缀：.tar 改名 .tar.gz、
// gzip 改名 .tar 都能正确解。
func archiveIsGzip(archive string) (bool, error) {
	if fi, err := os.Stat(archive); err != nil || !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%s 不是普通文件", archive)
	}
	f, err := os.Open(archive)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var magic [2]byte
	n, _ := io.ReadFull(f, magic[:])
	return n == 2 && magic[0] == 0x1f && magic[1] == 0x8b, nil
}

// checkArchiveEntries 解压前扫一遍包内路径：越界路径、指向包外的链接、
// 链接名之下的条目、设备文件一律拒绝，防写到目标目录外。
func checkArchiveEntries(archive string) error {
	if fi, err := os.Stat(archive); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", archive)
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", archive)
	}
	var r io.Reader = f
	if gz, err := archiveIsGzip(archive); err != nil {
		return err
	} else if gz {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("读不了这个压缩包：%v", err)
		}
		defer gz.Close()
		r = gz
	}
	// 解压流计数限额：gzip 炸弹在扫描阶段就停。
	limited := &countingReader{r: r, limit: maxArchiveBytes}
	tr := tar.NewReader(limited)
	links := map[string]bool{}
	var names []string
	var total int64
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if limited.over {
				return fmt.Errorf("压缩包太大（解压后超过 %s），拒绝解压。", files.FormatSize(maxArchiveBytes))
			}
			return fmt.Errorf("读不了这个压缩包：%v", err)
		}
		count++
		if count > maxArchiveEntries {
			return fmt.Errorf("压缩包条目太多（超过 %d 项），拒绝解压。", maxArchiveEntries)
		}
		total += hdr.Size
		if total > maxArchiveBytes {
			return fmt.Errorf("压缩包太大（解压后超过 %s），拒绝解压。", files.FormatSize(maxArchiveBytes))
		}
		if unsafeArchivePath(hdr.Name) {
			return fmt.Errorf("包里有越界路径 %q，拒绝解压。", hdr.Name)
		}
		if hdr.Mode&0o7000 != 0 {
			return fmt.Errorf("包里 %q 带 setuid/setgid/sticky 特殊权限位，拒绝解压。", hdr.Name)
		}
		name := path.Clean(hdr.Name)
		names = append(names, name)
		// 条目在链接名之下：逐级祖先查链接集合，O(深度) 不做 O(n²)。
		for parent := path.Dir(name); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if links[parent] {
				return fmt.Errorf("包里 %q 在链接 %q 之下，拒绝解压。", name, parent)
			}
		}
		switch hdr.Typeflag {
		case tar.TypeSymlink, tar.TypeLink:
			if unsafeArchivePath(hdr.Linkname) {
				return fmt.Errorf("包里有指向包外的链接 %q，拒绝解压。", hdr.Name)
			}
			links[name] = true
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return fmt.Errorf("包里有设备文件 %q，拒绝解压。", hdr.Name)
		}
	}
	// 链接条目排在被压条目之后也要拦：第二遍逐名查祖先链接集合。
	for _, name := range names {
		for parent := path.Dir(name); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if links[parent] {
				return fmt.Errorf("包里 %q 在链接 %q 之下，拒绝解压。", name, parent)
			}
		}
	}
	return nil
}

type countingReader struct {
	r     io.Reader
	n     int64
	limit int64
	over  bool
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.limit {
		c.over = true
		return n, fmt.Errorf("archive too large")
	}
	return n, err
}

// openChmodPath 目录树右键改权限：先查当前权限位再开弹窗。
func (a *app) openChmodPath(t *tab, dir string) {
	snap := t.snapshot()
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil {
		release()
		return
	}
	go func() {
		defer recoverPanic("修改权限")
		defer release()
		var e files.Entry
		err := t.runFilesOpTimeout(fc, release, 30*time.Second, func() error {
			var err error
			e, err = fc.Stat(dir)
			return err
		})
		if err != nil {
			errorDialogRaw("读不到权限", dir+" 的权限读不到。", err.Error())
			return
		}
		e.Name, e.IsDir = path.Base(dir), true
		if dir == "/" {
			e.Name = "/"
		}
		a.onMainIfCurrent(t, snap, func() { a.openChmodIn(t, e, files.Parent(dir)) })
	}()
}
