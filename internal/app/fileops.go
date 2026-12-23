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
	menuAddIcon(m, "新建文件", miNewFile, ready, func() { a.openNameIn("newfile", "", dir) })
	menuAddIcon(m, "新建文件夹", miNewDir, ready, func() { a.openNameIn("mkdir", "", dir) })
	m.Separator()
	menuAddIcon(m, "重命名", miEdit, sel, func() { a.openNameIn("rename", ft.e.Name, ft.dir) })
	menuAddIcon(m, "删除", miTrash, sel, func() { a.askDelete(ft.e, ft.dir) }).Danger()
	menuAddIcon(m, "快速删除（rm 命令）", miTrash, sel, func() { a.askRm(ft.path()) }).Danger()
	m.Separator()
	menuAddIcon(m, "修改权限", miLock, sel, func() { a.openChmodIn(ft.e, ft.dir) })
}

// treeMenu 目录树右键：作用于右键的目录，右键同时选中它（高亮，
// 不跳转）。根目录重命名/删除/快速删除置灰。
func (a *app) treeMenu(m *ui.Menu, t *tab, dir string) {
	menuStyle(m)
	a.treeSel = dir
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
	menuAddIcon(m, "新建文件夹", miNewDir, ready, func() { a.openNameIn("mkdir", "", dir) })
	menuAddIcon(m, "重命名", miEdit, ready && !root, func() { a.openNameIn("rename", name, parent) })
	menuAddIcon(m, "删除", miTrash, ready && !root, func() {
		a.askDelete(files.Entry{Name: name, IsDir: true}, parent)
	}).Danger()
	menuAddIcon(m, "快速删除（rm 命令）", miTrash, ready && !root, func() { a.askRm(dir) }).Danger()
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
	menuAddIcon(m, "修改权限", miLock, ready, func() { a.openChmodPath(t, dir) })
}

// askDelete 普通删除确认，dir 为目标所在目录。
func (a *app) askDelete(e files.Entry, dir string) {
	a.delTarget, a.delDir = e, dir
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
func (a *app) askRm(p string) {
	if files.IsProtectedPath(p) {
		errorDialog("不能快速删除 "+p,
			p+" 是系统关键目录，快速删除拒绝执行。要删里面的东西，进目录里选具体的删。")
		return
	}
	a.rmPath = p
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
				t := a.active()
				snap := t.snapshot()
				if t == nil || snap.sess == nil {
					return
				}
				p := a.rmPath
				go func() {
					defer recoverPanic("快速删除")
					out, err := snap.sess.RunTimeout(files.RmCmd(p), 30*time.Minute)
					if err != nil {
						errorDialogRaw("快速删除失败", errHuman, strings.TrimSpace(out+"\n"+err.Error()))
					}
					a.onMainIfCurrent(t, snap, func() { a.afterRemove(t, p) })
				}()
			})
		})
	})
}

// copyEntry 记住要复制的远程路径，粘贴时服务器内 cp。
func (a *app) copyEntry(t *tab, ft fileTarget) {
	a.fileClipTab, a.fileClipPath = t, ft.path()
	a.fileClipName, a.fileClipIsDir = ft.e.Name, ft.e.IsDir
	mygo.NewNotification(mygo.NotificationOptions{
		Title: "已复制 " + ft.e.Name, Body: "到目标目录右键粘贴",
	}).Show()
}

func (a *app) canPaste(t *tab) bool {
	return t != nil && a.fileClipTab == t && a.fileClipPath != ""
}

// pasteEntry 把复制的项粘到 dir，重名自动加「副本」。
func (a *app) pasteEntry(t *tab, dir string) {
	snap := t.snapshot()
	fc, sess := t.filesClientFor(snap), snap.sess
	if !a.canPaste(t) {
		return
	}
	if fc == nil || sess == nil {
		errorDialog("不能粘贴", "连接已断开，重新连接后再粘贴。")
		return
	}
	src, name, isDir := a.fileClipPath, a.fileClipName, a.fileClipIsDir
	if isDir && (dir == src || strings.HasPrefix(dir, src+"/")) {
		errorDialog("不能粘贴", "不能把文件夹粘贴到它自己里面。")
		return
	}
	go func() {
		defer recoverPanic("粘贴")
		// 经符号链接别名把目录粘进自身：先解析真实路径再比前缀。
		if isDir && sess != nil {
			out, err := sess.RunTimeout("readlink -f -- "+files.ShellQuote(src)+
				"; readlink -f -- "+files.ShellQuote(dir), 30*time.Second)
			if err == nil {
				lines := strings.Split(strings.TrimSpace(out), "\n")
				if len(lines) == 2 {
					rs, rd := strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
					if rd == rs || strings.HasPrefix(rd, rs+"/") {
						errorDialog("不能粘贴", "不能把文件夹粘贴到它自己里面。")
						return
					}
				}
			}
		}
		dstName := files.PasteName(name, func(n string) bool {
			return fc.Exists(files.Join(dir, n))
		})
		dst := files.Join(dir, dstName)
		if fc.Exists(dst) {
			errorDialog("不能粘贴", dst+" 已存在，刷新后再粘贴。")
			return
		}
		out, err := sess.RunTimeout(files.CopyCmd(src, dst), 30*time.Minute)
		fc.Invalidate(dir)
		if err != nil {
			errorDialogRaw("粘贴失败 "+name, errHuman, strings.TrimSpace(out+"\n"+err.Error()))
			return
		}
		a.loadDirMode(t, "", navFresh)
	}()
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
		a.openNameIn("rename", e.Name, t.fileDir)
	case ev.Key == ui.KeyDelete && ev.Mods == 0 && ok:
		a.askDelete(e, t.fileDir)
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
	if t.filesClient() == nil || t.snapshot().sess == nil {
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
		if _, err := os.Stat(local); err == nil &&
			!a.confirm("覆盖本地文件？", local+" 已存在，覆盖它？", "覆盖") {
			return
		}
		tmp := remoteTmp()
		a.queueTransfer(t, transfers.Download, name, local, ft.path(), 0,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				out, err := sess.RunCtx(ctx, files.TarPackCmd(ft.dir, ft.e.Name, tmp))
				if err != nil {
					if ctx.Err() != nil {
						_ = fc.RemoveAll(tmp)
						return ctx.Err()
					}
					_ = fc.RemoveAll(tmp)
					return packError("打包下载", out, err)
				}
				defer fc.RemoveAll(tmp)
				return fc.DownloadCtx(ctx, tmp, local, a.progress(t, "打包下载 "+name, id), a.transferNote(id))
			},
			func(err error) {
				if err != nil && !isCancelErr(err) {
					errorDialogRaw("打包下载失败 "+ft.e.Name, errHuman, err.Error())
				}
			})
	}()
}

// packUploadDir 本地文件夹先打成 tar.gz，上传后服务器解压到 dir。
func (a *app) packUploadDir(t *tab, dir string) {
	if t.filesClient() == nil || t.snapshot().sess == nil {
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
		snap := t.snapshot()
		fc, sess := t.filesClientFor(snap), snap.sess
		if fc == nil || sess == nil {
			return
		}
		if fc.Exists(files.Join(dir, name)) &&
			!a.confirm("覆盖远程文件夹？",
				files.Join(dir, name)+" 已存在，解压会覆盖同名文件，继续？", "覆盖") {
			return
		}
		a.queueTransfer(t, transfers.Upload, name+".tar.gz", local, dir, 0,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				archive, err := tarLocalDir(local)
				if err != nil {
					return err
				}
				defer os.Remove(archive)
				return a.uploadAndExtract(ctx, t, fc, sess, archive, dir, id)
			},
			func(err error) {
				if err != nil && !isCancelErr(err) {
					errorDialogRaw("打包上传失败 "+name, errHuman, err.Error())
				}
				a.loadDirMode(t, "", navFresh)
			})
	}()
}

// packUploadArchive 本地选现成压缩包，上传后服务器解压到 dir。
func (a *app) packUploadArchive(t *tab, dir string) {
	if t.filesClient() == nil || t.snapshot().sess == nil {
		return
	}
	go func() {
		defer recoverPanic("打包上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要上传解压的压缩包（tar.gz）",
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
		a.queueTransfer(t, transfers.Upload, name, local, dir, size,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				return a.uploadAndExtract(ctx, t, fc, sess, local, dir, id)
			},
			func(err error) {
				if err != nil && !isCancelErr(err) {
					errorDialogRaw("打包上传失败 "+name, errHuman, err.Error())
				}
				a.loadDirMode(t, "", navFresh)
			})
	}()
}

// uploadAndExtract 上传压缩包到服务器临时路径并解压，临时包必清理。
// 解压阶段取消：记录按取消走，远程命令跑完后后台清理临时包。
func (a *app) uploadAndExtract(ctx context.Context, t *tab, fc *files.Client, sess *sshconn.Session, archive, dir string, id int64) error {
	if fc == nil || sess == nil {
		return fmt.Errorf("连接已断开")
	}
	tmp := remoteTmp()
	if err := fc.UploadCtx(ctx, archive, tmp, a.progress(t, "打包上传", id), a.transferNote(id)); err != nil {
		_ = fc.RemoveAll(tmp)
		return err
	}
	if err := ctx.Err(); err != nil {
		_ = fc.RemoveAll(tmp)
		return err
	}
	out, err := sess.RunCtx(ctx, files.TarExtractCmd(dir, tmp))
	if ctx.Err() != nil {
		_ = fc.RemoveAll(tmp)
		fc.Invalidate(dir)
		return ctx.Err()
	}
	defer fc.RemoveAll(tmp)
	fc.Invalidate(dir)
	if err != nil {
		return packError("打包上传", out, err)
	}
	return nil
}

// tarLocalDir 把本地文件夹打成临时 tar.gz，返回路径（调用方删）。
func tarLocalDir(local string) (string, error) {
	f, err := os.CreateTemp("", "liteshell-*.tar.gz")
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	base := filepath.Dir(local)
	err = filepath.WalkDir(local, func(p string, d os.DirEntry, err error) error {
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
			linkname, _ = os.Readlink(p)
		}
		hdr, err := tar.FileInfoHeader(info, linkname)
		if err != nil {
			return err
		}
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
		_, err = io.Copy(tw, src)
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
	return f.Name(), nil
}

// unsafeArchivePath 路径是不是绝对路径或含 .. 段。
func unsafeArchivePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// checkArchiveEntries 解压前扫一遍包内路径：越界路径、指向包外的链接、
// 链接名之下的条目、设备文件一律拒绝，防写到目标目录外。
func checkArchiveEntries(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(archive), ".gz") ||
		strings.HasSuffix(strings.ToLower(archive), ".tgz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("读不了这个压缩包：%v", err)
		}
		defer gz.Close()
		r = gz
	}
	tr := tar.NewReader(r)
	var names []string
	var links []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读不了这个压缩包：%v", err)
		}
		if unsafeArchivePath(hdr.Name) {
			return fmt.Errorf("包里有越界路径 %q，拒绝解压。", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeSymlink, tar.TypeLink:
			if unsafeArchivePath(hdr.Linkname) {
				return fmt.Errorf("包里有指向包外的链接 %q，拒绝解压。", hdr.Name)
			}
			links = append(links, path.Clean(hdr.Name))
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return fmt.Errorf("包里有设备文件 %q，拒绝解压。", hdr.Name)
		}
		names = append(names, path.Clean(hdr.Name))
	}
	for _, name := range names {
		for _, link := range links {
			if strings.HasPrefix(name, link+"/") {
				return fmt.Errorf("包里 %q 在链接 %q 之下，拒绝解压。", name, link)
			}
		}
	}
	return nil
}

// openChmodPath 目录树右键改权限：先查当前权限位再开弹窗。
func (a *app) openChmodPath(t *tab, dir string) {
	snap := t.snapshot()
	fc := t.filesClient()
	if fc == nil {
		return
	}
	go func() {
		defer recoverPanic("修改权限")
		e, err := fc.Stat(dir)
		if err != nil {
			errorDialogRaw("读不到权限", dir+" 的权限读不到。", err.Error())
			return
		}
		e.Name, e.IsDir = path.Base(dir), true
		if dir == "/" {
			e.Name = "/"
		}
		a.onMainIfCurrent(t, snap, func() { a.openChmodIn(e, files.Parent(dir)) })
	}()
}
