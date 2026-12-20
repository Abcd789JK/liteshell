package transfers

import (
	"testing"
	"time"
)

// 速度：进行中采样差平滑，完成切平均速度。
func TestSpeed(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	r := New()
	r.now = func() time.Time { return now }
	id := r.Start(Download, "a.bin", "/tmp/a.bin", "/root/a.bin", 10000)

	now = now.Add(time.Second)
	r.Progress(id, 1000, 0) // 1 秒传 1000，速度 1000
	if got := r.List()[0].Speed; got != 1000 {
		t.Errorf("首采样速度应 1000，实测 %v", got)
	}
	now = now.Add(time.Second)
	r.Progress(id, 3000, 0) // 本段 2000/s，平滑后 1500
	if got := r.List()[0].Speed; got != 1500 {
		t.Errorf("平滑速度应 1500，实测 %v", got)
	}
	now = now.Add(8 * time.Second)
	r.Finish(id, nil) // 共 10 秒传满 10000，平均 1000
	rec := r.List()[0]
	if rec.Speed != 1000 {
		t.Errorf("完成平均速度应 1000，实测 %v", rec.Speed)
	}
}
