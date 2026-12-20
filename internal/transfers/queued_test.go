package transfers

import (
	"errors"
	"testing"
	"time"
)

func TestQueuedLifecycle(t *testing.T) {
	r := New()
	now := time.Date(2026, 12, 19, 21, 0, 0, 0, time.Local)
	r.now = func() time.Time { return now }

	id := r.StartQueued(Upload, "a.txt", `C:\a.txt`, "/root/a.txt", 100)
	list := r.List()
	if len(list) != 1 || list[0].ID != id || list[0].Status != Queued {
		t.Fatalf("登记为排队中: %+v", list)
	}
	if list[0].Percent() != -1 {
		t.Fatalf("排队中 Percent 应为 -1（未开始，不显示百分比）: %d", list[0].Percent())
	}
	if r.FinishedCount() != 0 {
		t.Fatal("排队中不算已完成")
	}
	// 排队中报进度不生效。
	r.Progress(id, 40, 100)
	if r.List()[0].Done != 0 {
		t.Fatal("排队中的记录不应被进度改动")
	}
	// 清空已完成不能清掉排队中的。
	r.ClearFinished()
	if len(r.List()) != 1 {
		t.Fatal("ClearFinished 不能清掉 Queued")
	}

	// 转 Running，Started 更新为真正开始的时间。
	now = now.Add(time.Minute)
	if !r.MarkRunning(id) {
		t.Fatal("Queued 转 Running 应返回 true")
	}
	rec := r.List()[0]
	if rec.Status != Running || !rec.Started.Equal(now) {
		t.Fatalf("转 Running 后状态与开始时间: %+v", rec)
	}
	// 已是 Running 再调不动，Started 不刷新。
	now = now.Add(time.Minute)
	if r.MarkRunning(id) {
		t.Fatal("已是 Running 时 MarkRunning 应返回 false")
	}
	if !r.List()[0].Started.Equal(now.Add(-time.Minute)) {
		t.Fatal("重复 MarkRunning 不应刷新 Started")
	}
	if r.MarkRunning(9999) {
		t.Fatal("未知 id 应返回 false")
	}

	r.Finish(id, nil)
	if r.List()[0].Status != Done || r.FinishedCount() != 1 {
		t.Fatalf("完成: %+v", r.List()[0])
	}
	if r.MarkRunning(id) {
		t.Fatal("已完成不能转回 Running")
	}
	r.ClearFinished()
	if len(r.List()) != 0 {
		t.Fatal("已完成的应被清掉")
	}
}

func TestClearFinishedKeepsQueuedAndRunning(t *testing.T) {
	r := New()
	done := r.Start(Upload, "a", "a", "/a", 1)
	failed := r.Start(Upload, "b", "b", "/b", 1)
	running := r.Start(Download, "c", "c", "/c", 1)
	queued := r.StartQueued(Download, "d", "d", "/d", 1)
	r.Finish(done, nil)
	r.Finish(failed, errors.New("x"))
	if r.FinishedCount() != 2 {
		t.Fatalf("只数 Done/Failed: %d", r.FinishedCount())
	}
	r.ClearFinished()
	list := r.List()
	if len(list) != 2 || list[0].ID != queued || list[1].ID != running {
		t.Fatalf("只留 Queued 与 Running: %+v", list)
	}
}

// 排队中直接收尾（还没轮到就失败/取消）应记为失败，之后不能再转 Running。
func TestFinishFromQueued(t *testing.T) {
	r := New()
	id := r.StartQueued(Upload, "a", "a", "/a", 10)
	r.Finish(id, errors.New("已取消"))
	rec := r.List()[0]
	if rec.Status != Failed || rec.Err != "已取消" || rec.Finished.IsZero() {
		t.Fatalf("排队中收尾: %+v", rec)
	}
	if r.MarkRunning(id) {
		t.Fatal("已失败不能转 Running")
	}
	if r.FinishedCount() != 1 {
		t.Fatal("排队中失败后算已完成")
	}
}
