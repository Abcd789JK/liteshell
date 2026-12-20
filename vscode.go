// 用 VS Code 打开远程文件：下到 exe 同目录 temp，监听变化自动上传回远程。
// 关标签时先把未上传的改动传上去，传不上去就保留临时文件并弹窗说明路径；
// 关标签之后 VS Code 里再保存不会再同步。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Abcd789JK/liteshell/internal/extedit"
	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/store"
	"github.com/Abcd789JK/liteshell/internal/transfers"
	"github.com/egoist/mygo"
)

type extWatcher struct {
	tab     *tab
	remote  string
	local   string
	tracker *extedit.Tracker
	stop    chan struct{}
	seen    string // 防抖：上次看到的内容哈希
	seenAt  time.Time
}

// VS Code 检测缓存：菜单构建在 UI 线程，不每次右键都扫 PATH 和安装目录。
// 结果缓存 5 分钟，刚装完 VS Code 最多等 5 分钟或重启出现。
var (
	findCodeFunc = extedit.FindCode
	codeCacheMu  sync.Mutex
	codeCacheAt  time.Time
	codeCacheVal string
	codeCached   bool
)

// hasVSCode 本机装了 VS Code 才在菜单里显示「用 VS Code 打开」。
func hasVSCode() bool {
	codeCacheMu.Lock()
	defer codeCacheMu.Unlock()
	if !codeCached || time.Since(codeCacheAt) > 5*time.Minute {
		codeCacheVal = findCodeFunc()
		codeCacheAt = time.Now()
		codeCached = true
	}
	return codeCacheVal != ""
}

// openInVSCode 右键「用 VS Code 打开」。
func (a *app) openInVSCode(t *tab, e files.Entry) {
	if t.files == nil || e.IsDir {
		return
	}
	remote := files.Join(t.fileDir, e.Name)
	go func() {
		defer recoverPanic("VS Code")
		code := extedit.FindCode()
		if code == "" {
			errorDialog("没找到 VS Code",
				"系统里没找到 code 命令或 VS Code 安装目录，先装 VS Code 并勾选加入 PATH。")
			return
		}
		dir, err := store.Dir()
		if err != nil {
			errorDialogRaw("找不到配置目录", errHuman, err.Error())
			return
		}
		sum := sha256.Sum256([]byte(t.id + remote))
		tmpDir := filepath.Join(dir, "temp", hex.EncodeToString(sum[:8]))
		if err := os.MkdirAll(tmpDir, 0o700); err != nil {
			errorDialogRaw("建临时目录失败", errHuman, err.Error())
			return
		}
		local := files.LocalJoin(tmpDir, e.Name)
		id := a.startTransfer(transfers.Download, e.Name, local, remote, e.Size)
		err = t.files.Download(remote, local, a.progress(t, "下载 "+e.Name, id))
		a.finishTransfer(id, err)
		if err != nil {
			errorDialogRaw("下载失败 "+e.Name, errHuman, err.Error())
			return
		}
		data, err := os.ReadFile(local)
		if err != nil {
			errorDialogRaw("读临时文件失败", errHuman, err.Error())
			return
		}
		if err := extedit.Command(code, local).Start(); err != nil {
			errorDialogRaw("启动 VS Code 失败", errHuman, err.Error())
			return
		}
		w := &extWatcher{tab: t, remote: remote, local: local,
			tracker: extedit.NewTracker(data), stop: make(chan struct{})}
		mygo.RunOnMain(func() {
			// 键带标签 id：两个标签开同一远程路径互不顶掉。
			key := t.id + "\x00" + remote
			if old, ok := a.extWatchers[key]; ok {
				close(old.stop)
			}
			a.extWatchers[key] = w
			mygo.NewNotification(mygo.NotificationOptions{
				Title: "已用 VS Code 打开 " + e.Name, Body: "保存自动上传",
			}).Show()
		})
		go a.watchExt(w)
	}()
}

// watchExt 轮询临时文件，变化稳定 1 秒后上传（防抖）。
func (a *app) watchExt(w *extWatcher) {
	defer recoverPanic("VS Code 同步")
	for {
		select {
		case <-w.stop:
			return
		case <-time.After(time.Second):
		}
		data, err := os.ReadFile(w.local)
		if err != nil || !w.tracker.Changed(data) {
			w.seen = ""
			continue
		}
		sum := sha256.Sum256(data)
		h := hex.EncodeToString(sum[:])
		if h != w.seen {
			w.seen, w.seenAt = h, time.Now()
			continue
		}
		if time.Since(w.seenAt) < time.Second {
			continue
		}
		w.seen = ""
		a.uploadExt(w, data)
	}
}

// uploadExt 把临时文件传回远程，失败弹窗且保留改动等下次变化再试。
func (a *app) uploadExt(w *extWatcher, data []byte) bool {
	if w.tab.files == nil {
		errorDialog("上传失败", "连接已断开，改动保留在 "+w.local+"。")
		return false
	}
	id := a.startTransfer(transfers.Upload, filepath.Base(w.remote), w.local, w.remote, int64(len(data)))
	err := w.tab.files.WriteFile(w.remote, data)
	a.finishTransfer(id, err)
	if err != nil {
		errorDialogRaw("上传失败 "+filepath.Base(w.remote),
			"改动保留在 "+w.local+"，再保存一次会重试。", err.Error())
		return false
	}
	w.tracker.MarkUploaded(data)
	return true
}

// stopExtWatchers 关标签/退出时停监听：未上传改动先传，传不上去保留临时文件。
// 返回是否全部干净（可以删临时文件）。
func (a *app) stopExtWatchers(t *tab) {
	var mine []*extWatcher
	for remote, w := range a.extWatchers {
		if t == nil || w.tab == t {
			mine = append(mine, w)
			delete(a.extWatchers, remote)
		}
	}
	for _, w := range mine {
		close(w.stop)
		data, err := os.ReadFile(w.local)
		if err == nil && w.tracker.Dirty(data) {
			if !a.uploadExt(w, data) {
				continue // 保留临时文件，不删
			}
		}
		os.Remove(w.local)
		os.Remove(filepath.Dir(w.local))
	}
}
