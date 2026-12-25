package app

import (
	"testing"

	"github.com/Abcd789JK/liteshell/internal/monitor"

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
	if got := a.monData.Peek(); got == nil || got.host != cached.host || got.cpuPct != cached.cpuPct {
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
	// 轻采先排队时全采不被覆盖。
	<-a.monWake
	a.monFull.Store(false)
	a.wakeMonitorLight()
	a.wakeMonitor()
	if !a.monFull.Load() {
		t.Fatal("全采唤醒被轻采覆盖")
	}
}

// 切网卡立刻用已采到的各网卡速率与该网卡自己的历史刷新显示，
// 不等下一轮 SSH 采集；历史不和旧网卡混。
func TestApplyIfaceToViewInstant(t *testing.T) {
	v := &monView{
		iface: "vmbr0", rxRate: 4900, txRate: 49400, rateKnown: true,
		ifaces: []monitor.IfaceRate{
			{Name: "vmbr0", RxPerSec: 4900, TxPerSec: 49400},
			{Name: "nic3", RxPerSec: 7100, TxPerSec: 51900},
		},
		netRx: []float64{1, 2}, netTx: []float64{3, 4}, netMax: 4,
		hists: map[string]ifaceHist{
			"vmbr0": {rx: []float64{1, 2}, tx: []float64{3, 4}, max: 4},
			"nic3":  {rx: []float64{7}, tx: []float64{9}, max: 9},
		},
	}
	got := applyIfaceToView(v, "nic3")
	if got.iface != "nic3" || got.rxRate != 7100 || got.txRate != 51900 {
		t.Errorf("切换后速率没立刻变: %+v", got)
	}
	if len(got.netRx) != 1 || got.netRx[0] != 7 || got.netMax != 9 {
		t.Errorf("历史应是 nic3 自己的: rx=%v max=%v", got.netRx, got.netMax)
	}
	if v.iface != "vmbr0" {
		t.Error("原快照不该被改")
	}
	// 没历史的新网卡：曲线清空从头记，不混旧网卡的。
	got = applyIfaceToView(v, "veth9")
	if got.iface != "vmbr0" {
		t.Errorf("不存在的网卡应回退现有选择逻辑: %q", got.iface)
	}
}
