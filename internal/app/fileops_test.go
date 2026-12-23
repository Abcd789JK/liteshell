package app

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/egoist/mygo/ui"
)

// makeArchive 按条目造 tar.gz，返回路径。
func makeArchive(t *testing.T, entries []tar.Header) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, hdr := range entries {
		h := hdr
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("x"))
		}
	}
	tw.Close()
	gz.Close()
	f.Close()
	return p
}

func TestCheckArchiveEntries(t *testing.T) {
	safe := makeArchive(t, []tar.Header{
		{Name: "app/", Typeflag: tar.TypeDir},
		{Name: "app/main.txt", Typeflag: tar.TypeReg},
		{Name: "app/link", Typeflag: tar.TypeSymlink, Linkname: "main.txt"},
	})
	if err := checkArchiveEntries(safe); err != nil {
		t.Errorf("安全包被拒: %v", err)
	}
	bad := map[string][]tar.Header{
		"绝对链接": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/cron.d"},
			{Name: "link/evil", Typeflag: tar.TypeReg},
		},
		"相对越界链接": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../outside"},
		},
		"链接下文件": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "sub"},
			{Name: "link/evil", Typeflag: tar.TypeReg},
		},
		"硬链接越界": {
			{Name: "hard", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"},
		},
		"设备文件": {
			{Name: "dev0", Typeflag: tar.TypeChar},
		},
		"越界路径": {
			{Name: "../evil", Typeflag: tar.TypeReg},
		},
	}
	for name, entries := range bad {
		if err := checkArchiveEntries(makeArchive(t, entries)); err == nil {
			t.Errorf("%s 应被拒绝", name)
		}
	}
}

// 断开瞬间粘贴：会话已作废但旧客户端还在，应明确提示而不是静默无反应。
func TestPasteAfterDisconnectShowsError(t *testing.T) {
	a := &app{alertsMain: newAlertCenter()}
	old := currentApp.Swap(a)
	t.Cleanup(func() { currentApp.Store(old) })
	oldRun := runOnMain
	runOnMain = func(fn func()) { fn() }
	t.Cleanup(func() { runOnMain = oldRun })
	tb := &tab{id: "t1", exited: ui.NewSignal(true), files: &files.Client{}, filesGen: 1}
	tb.storeSnap(sessSnap{gen: 2}) // 已断开作废，sess 为空、代数已变
	a.fileClipTab, a.fileClipPath, a.fileClipName = tb, "/root/a.txt", "a.txt"
	a.pasteEntry(tb, "/root")
	deadline := time.Now().Add(2 * time.Second)
	for {
		a.alertsMain.mu.Lock()
		n := len(a.alertsMain.queue)
		if a.alertsMain.current != nil {
			n++
		}
		a.alertsMain.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("断开后粘贴应弹提示，不应静默无反应")
		}
		time.Sleep(time.Millisecond)
	}
}
