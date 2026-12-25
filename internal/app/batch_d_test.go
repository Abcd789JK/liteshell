package app

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/Abcd789JK/liteshell/internal/files"
	"github.com/Abcd789JK/liteshell/internal/settings"
	"github.com/Abcd789JK/liteshell/internal/sshconn"
	"github.com/Abcd789JK/liteshell/internal/transfers"
)

func TestSettingsSaveDebouncedAndFlush(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	a.setStamp = stampOf(a.settingsPath)
	for i := 0; i < 20; i++ {
		w := float32(400 + i)
		a.updateSettings(func(st *settings.Settings) {
			st.FileColumnWidths = map[string]float32{"name": w}
		})
	}
	if _, err := os.Stat(a.settingsPath); !os.IsNotExist(err) {
		t.Fatalf("防抖窗口内不应落盘，stat err=%v", err)
	}
	a.flushSettings()
	data, err := os.ReadFile(a.settingsPath)
	if err != nil || len(data) == 0 {
		t.Fatalf("flush 后应落盘: %v", err)
	}
	if got := a.getSettings().FileColumnWidths["name"]; got != 419 {
		t.Fatalf("应保存最后值 419，实得 %v", got)
	}
	// 无变化不重刷版本计数。
	ver := a.setVer.Peek()
	a.updateSettings(func(st *settings.Settings) {})
	if a.setVer.Peek() != ver {
		t.Fatal("无变化 updateSettings 不应触发应用")
	}
}

func TestFileEntriesLargeAsyncDebounced(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	list := make([]files.Entry, 5000)
	for i := range list {
		list[i] = files.Entry{Name: fmt.Sprintf("f%05d.txt", 5000-i)}
	}
	a.fileList.Set(list)
	if got := a.fileEntries(); got != nil {
		t.Fatalf("大目录首次应后台算、先给空，实得 %d 条", len(got))
	}
	waitFor(t, "大目录后台排序完成", func() bool {
		return len(a.fileEntries()) == 5000 && a.fileEntries()[0].Name == "f00001.txt"
	})
	// 改过滤：同列表先给旧结果，防抖后换新结果。
	a.fileFilter.Set("f04999")
	if got := a.fileEntries(); len(got) != 5000 {
		t.Fatalf("过滤计算中应先给旧结果，实得 %d", len(got))
	}
	waitFor(t, "大目录后台过滤完成", func() bool {
		got := a.fileEntries()
		return len(got) == 1 && got[0].Name == "f04999.txt"
	})
}

func TestQueueTransferCap(t *testing.T) {
	syncMainForTest(t)
	a := fakeApp(t)
	for i := 0; i < maxActiveTransfers; i++ {
		a.transfers.StartQueued(transfers.Upload, "x", "x", "/x", 1)
	}
	tb := &tab{id: "t1"}
	var doneErr error
	a.queueTransfer(tb, 0, transfers.Upload, "y", "y", "/y", 1,
		func(ctx context.Context, id int64, fc *files.Client, sess *sshconn.Session) error {
			t.Error("超上限不应运行")
			return nil
		}, func(err error) { doneErr = err })
	if doneErr == nil {
		t.Fatal("超上限应通过 done 报错")
	}
	found := false
	for _, rec := range a.transfers.List() {
		if rec.Name == "y" && rec.Status == transfers.Failed {
			found = true
		}
	}
	if !found {
		t.Fatal("超上限应留一条失败记录")
	}
}
