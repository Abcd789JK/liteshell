package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestSetActiveShowsMonCacheAndWakes 切标签立刻显示缓存快照并唤醒采集。
func TestSetActiveShowsMonCacheAndWakes(t *testing.T) {
	a := fakeApp(t)
	cached := &monView{host: "192.0.2.10", hasData: true, cpuPct: 42,
		netRx: []float64{1, 2, 3}, latHist: []float64{10, 20}}
	t1 := &tab{id: "t1", title: "hk", host: "192.0.2.10",
		exited: ui.NewSignal(false), monCache: cached, monIfaces: []string{"eth0"}}
	t2 := &tab{id: "t2", title: "jp", host: "192.0.2.20", exited: ui.NewSignal(true)}
	a.tabs.Set([]*tab{t1, t2})
	a.setActive("t1")
	if got := a.monData.Peek(); got != cached {
		t.Fatalf("切标签没立刻显示缓存: %+v", got)
	}
	if len(a.monIfaces.Peek()) != 1 {
		t.Fatalf("网卡列表没跟缓存走: %v", a.monIfaces.Peek())
	}
	select {
	case <-a.monWake:
	default:
		t.Fatal("切标签没唤醒监控采集")
	}
	// 已断开无缓存：立刻占位，不等轮询。
	a.setActive("t2")
	if got := a.monData.Peek(); got == nil || got.status != "已断开" {
		t.Fatalf("已断开占位不对: %+v", got)
	}
	select {
	case <-a.monWake:
	default:
		t.Fatal("第二次切换没唤醒")
	}
	// wakeMonitor 不阻塞、多次合并。
	a.wakeMonitor()
	a.wakeMonitor()
}
