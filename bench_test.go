package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// BenchmarkMainFrame 主窗口监控数据变化后一帧（布局+绘制整棵 UI 树）。
func BenchmarkMainFrame(b *testing.B) {
	a := fakeApp(&testing.T{})
	tt := ui.NewTester(a.view, 1280, 820)
	defer tt.Close()
	tt.Frame()
	v := *a.monData.Peek()
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		nv := v
		nv.cpuPct = float64(i % 100)
		a.monData.Set(&nv)
		tt.Frame()
	}
}

// BenchmarkMonitorFrame 监控列数据变化后一帧（每 2 秒刷新走这条）。
func BenchmarkMonitorFrame(b *testing.B) {
	a := fakeApp(&testing.T{})
	tt := ui.NewTester(a.monitorPane, 300, 820)
	defer tt.Close()
	tt.Frame()
	v := *a.monData.Peek()
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		nv := v
		nv.cpuPct = float64(i % 100)
		a.monData.Set(&nv)
		tt.Frame()
	}
}
