package transfers

import (
	"errors"
	"testing"
	"time"
)

func TestRegistryLifecycle(t *testing.T) {
	r := New()
	now := time.Date(2026, 12, 19, 19, 30, 0, 0, time.Local)
	r.now = func() time.Time { return now }

	id1 := r.Start(Upload, "a.txt", `C:\a.txt`, "/root/a.txt", 100)
	id2 := r.Start(Download, "dir", `C:\dir`, "/root/dir", 0)
	if id1 == id2 {
		t.Fatal("id 不能重复")
	}
	r.Progress(id1, 40, 100)
	r.Progress(id2, 500, 1000) // 文件夹总量后到
	list := r.List()
	if len(list) != 2 || list[0].ID != id2 {
		t.Fatalf("最新在前: %+v", list)
	}
	if list[1].Percent() != 40 || list[1].Status != Running {
		t.Fatalf("进度: %+v", list[1])
	}
	if list[0].Size != 1000 || list[0].Percent() != 50 {
		t.Fatalf("总量应被进度更新: %+v", list[0])
	}

	r.Finish(id1, nil)
	r.Finish(id2, errors.New("连接断开"))
	list = r.List()
	if list[1].Status != Done || list[1].Done != 100 || list[1].Percent() != 100 {
		t.Fatalf("完成应补满进度: %+v", list[1])
	}
	if list[0].Status != Failed || list[0].Err != "连接断开" {
		t.Fatalf("失败保留原因: %+v", list[0])
	}
	if list[0].Finished.IsZero() || !list[0].Started.Equal(now) {
		t.Fatalf("时间: %+v", list[0])
	}
	// 结束后再报进度不改状态。
	r.Progress(id1, 1, 100)
	if r.List()[1].Done != 100 {
		t.Fatal("已结束的记录不应被进度改动")
	}
}

func TestClearFinishedKeepsRunning(t *testing.T) {
	r := New()
	done := r.Start(Upload, "a", "a", "/a", 1)
	running := r.Start(Download, "b", "b", "/b", 1)
	failed := r.Start(Upload, "c", "c", "/c", 1)
	r.Finish(done, nil)
	r.Finish(failed, errors.New("x"))
	r.ClearFinished()
	list := r.List()
	if len(list) != 1 || list[0].ID != running {
		t.Fatalf("只留进行中的: %+v", list)
	}
	if r.FinishedCount() != 0 {
		t.Fatal("清空后已完成数为 0")
	}
}

func TestPercentUnknownTotal(t *testing.T) {
	rec := Record{Size: 0, Done: 10, Status: Running}
	if rec.Percent() != -1 {
		t.Fatalf("总量未知返回 -1: %d", rec.Percent())
	}
	rec.Status = Done
	if rec.Percent() != 100 {
		t.Fatalf("完成为 100: %d", rec.Percent())
	}
}
