// 上传/下载触发与传输进度。
package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
)

// progress 更新传输记录（进度在传输页看），节流刷新。
func (a *app) progress(t *tab, name string, id int64) files.Progress {
	last := time.Time{}
	return func(done, total int64) {
		if time.Since(last) < 200*time.Millisecond && done < total {
			return
		}
		last = time.Now()
		a.transfers.Progress(id, done, total)
		a.refreshTransfersProgress()
	}
}

// confirm 后台弹窗确认，默认取消。
func (a *app) confirm(title, msg, ok string) bool {
	return a.alertsMain.ask(&alertReq{kind: alertConfirm, title: title, body: msg,
		buttons: []alertButton{{label: "取消"}, {label: ok, danger: true}}}) == 1
}

// transferDoneDialog 传输收尾弹窗：意图过期提示重新操作，
// 用户取消不弹窗，其余失败报原始错误。
func transferDoneDialog(title string, err error) {
	switch {
	case err == nil:
	case isStaleErr(err):
		errorDialog("操作已取消", staleIntentMsg)
	case !isCancelErr(err):
		errorDialogRaw(title, errHuman, err.Error())
	}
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
	if t == nil || t.filesClient() == nil {
		return
	}
	snap := t.snapshot() // 意图产生时捕获，选文件弹窗期间重连不落到新会话
	go func() {
		defer recoverPanic("上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要上传的文件", Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.uploadPaths(t, snap, dir, paths)
	}()
}

// uploadDirTo 选本地文件夹传到指定远程目录（目录树右键用）。
func (a *app) uploadDirTo(dir string) {
	t := a.active()
	if t == nil || t.filesClient() == nil {
		return
	}
	snap := t.snapshot() // 意图产生时捕获，选文件弹窗期间重连不落到新会话
	go func() {
		defer recoverPanic("上传")
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: a.win, Title: "选要上传的文件夹", Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.uploadPaths(t, snap, dir, paths)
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
// snap 是意图产生时捕获的会话快照：先逐个确认覆盖，同批重名目标让
// 用户选留哪份，再全部进并行队列；确认期间断开/重连整批取消并提示，
// 不把旧会话确认的覆盖落到新会话。都传完刷新一次列表。后台调用。
func (a *app) uploadPaths(t *tab, snap sessSnap, dir string, paths []string) {
	fc, release := t.filesClientForAcquire(snap)
	if fc == nil {
		release()
		if !a.intentCurrent(t, snap.gen) {
			errorDialog("操作已取消", staleIntentMsg)
		}
		return
	}
	defer release()
	var jobs []uploadJob
	for _, local := range paths {
		if !a.intentCurrent(t, snap.gen) {
			errorDialog("操作已取消", staleIntentMsg)
			return
		}
		if t.filesClientFor(snap) != fc {
			// exists 超时已毒化/关掉这条文件连接：整批停下，
			// 不逐个文件在死连接上重复报错刷弹窗。
			errorDialog("操作已取消", "文件连接已重置，请刷新后重新上传。")
			return
		}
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
		exists, clear := existsTimeout(t, context.Background(), fc, release, remote, 10*time.Second)
		if !clear {
			errorDialog("检查远程文件失败", remote+" 是否存在没查清，为防误覆盖已跳过。")
			continue
		}
		if exists {
			// 按目标实际类型提示；文件传到目录/特殊文件上直接拒绝。
			kind := "文件"
			if te, terr := fc.Lstat(remote); terr == nil {
				switch {
				case te.IsDir:
					kind = "文件夹"
				case te.Mode&os.ModeSymlink != 0:
					kind = "符号链接（只替换链接本身，不动目标）"
				case !te.Mode.IsRegular():
					errorDialog("不能覆盖", remote+" 是特殊文件，拒绝覆盖。")
					continue
				}
				if te.IsDir && !info.IsDir() {
					errorDialog("不能覆盖", remote+" 是文件夹，不能用文件覆盖它。")
					continue
				}
			}
			if !a.confirm("覆盖远程"+kind+"？",
				remote+" 已存在，同名"+kind+"会被覆盖，继续？", "覆盖") {
				continue
			}
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return
	}
	if !a.intentCurrent(t, snap.gen) {
		errorDialog("操作已取消", staleIntentMsg)
		return
	}
	var left atomic.Int64
	left.Store(int64(len(jobs)))
	var staleOnce sync.Once
	for _, j := range jobs {
		j := j
		a.queueTransfer(t, snap.gen, transfers.Upload, j.name, j.local, j.remote, j.size,
			func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
				if j.isDir {
					return fc.UploadDirCtx(ctx, j.local, dir, a.dirProgress(t, "上传", id), a.transferNote(id))
				}
				return fc.UploadCtx(ctx, j.local, j.remote, a.progress(t, "上传 "+j.name, id), a.transferNote(id))
			},
			func(err error) {
				if isStaleErr(err) {
					staleOnce.Do(func() { errorDialog("操作已取消", staleIntentMsg) })
				} else {
					transferDoneDialog("上传失败 "+j.name, err)
				}
				if left.Add(-1) == 0 {
					a.onMainIfCurrent(t, snap, func() { a.loadDir(t, dir) })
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
	if t.filesClient() == nil {
		return
	}
	snap := t.snapshot() // 意图产生时捕获，选保存位置/确认期间重连不落到新会话
	e := files.Entry{Name: name, IsDir: isDir, Size: size}
	go func() {
		defer recoverPanic("下载")
		done := func(err error) { transferDoneDialog("下载失败 "+e.Name, err) }
		if t.filesClientFor(snap) == nil && !a.intentCurrent(t, snap.gen) {
			errorDialog("操作已取消", staleIntentMsg)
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
			if err := os.MkdirAll(bases[0], 0o755); err != nil {
				errorDialogRaw("下载目录建不了", errHuman, err.Error())
				return
			}
			target := files.LocalJoin(bases[0], e.Name)
			if li, err := os.Lstat(target); err == nil {
				kind := "文件夹"
				if li.Mode()&os.ModeSymlink != 0 {
					errorDialog("不能覆盖", target+" 是符号链接，拒绝往链接目标里下载，先移走它。")
					return
				} else if !li.IsDir() {
					kind = "文件"
				}
				if !a.confirm("覆盖本地"+kind+"？", target+" 已存在，同名文件会被覆盖，继续？", "覆盖") {
					return
				}
			} else if !os.IsNotExist(err) {
				errorDialogRaw("检查本地目标失败", target+" 是否存在没查清，为防误覆盖已取消。", err.Error())
				return
			}
			base := bases[0]
			a.queueTransfer(t, snap.gen, transfers.Download, e.Name, target, remote, 0,
				func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
					return fc.DownloadDirCtx(ctx, remote, base, a.dirProgress(t, "下载", id), a.transferNote(id))
				}, done)
		} else {
			local := ""
			if dd := a.getSettings().DownloadDir; dd != "" {
				if err := os.MkdirAll(dd, 0o755); err != nil {
					errorDialogRaw("下载目录建不了", errHuman, err.Error())
					return
				}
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
			if li, err := os.Lstat(local); err == nil {
				kind := "文件"
				switch {
				case li.IsDir():
					errorDialog("不能覆盖", local+" 是文件夹，不能用文件覆盖它。")
					return
				case li.Mode()&os.ModeSymlink != 0:
					kind = "符号链接（只替换链接本身，不动目标）"
				case !li.Mode().IsRegular():
					errorDialog("不能覆盖", local+" 是特殊文件，拒绝覆盖。")
					return
				}
				if !a.confirm("覆盖本地"+kind+"？", local+" 已存在，覆盖它？", "覆盖") {
					return
				}
			} else if !os.IsNotExist(err) {
				errorDialogRaw("检查本地目标失败", local+" 是否存在没查清，为防误覆盖已取消。", err.Error())
				return
			}
			a.queueTransfer(t, snap.gen, transfers.Download, e.Name, local, remote, e.Size,
				func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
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
		a.refreshTransfersProgress()
	}
}

// openNameIn 打开新建/重命名输入框，dir 为操作所在目录（目录树右键
