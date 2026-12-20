package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// 历史图坐标铺满列宽：首点在左缘、末点在右缘，峰值贴顶留线宽，
// 零值压基线。单点落在右缘（画横线时从左缘拉过去）。
func TestChartPoints(t *testing.T) {
	r := ui.Rect{X: 10, Y: 20, W: 180, H: 30}
	pts := chartPoints(r, []float64{0, 50, 100}, 100)
	if len(pts) != 3 {
		t.Fatalf("点数 %d", len(pts))
	}
	if pts[0][0] != 10 || pts[2][0] != 189 {
		t.Errorf("首末 x = %v/%v, want 10/189", pts[0][0], pts[2][0])
	}
	if pts[0][1] != 49 { // 零值压基线（底 -1）
		t.Errorf("零值 y = %v, want 49", pts[0][1])
	}
	if pts[2][1] != 22 { // 峰值距顶 2，给 1.5 线宽留位
		t.Errorf("峰值 y = %v, want 22", pts[2][1])
	}
	one := chartPoints(r, []float64{100}, 100)
	if len(one) != 1 || one[0][0] != 189 || one[0][1] != 22 {
		t.Errorf("单点 = %v", one)
	}
	if got := chartPoints(r, nil, 100); len(got) != 0 {
		t.Errorf("空序列 = %v", got)
	}
}
