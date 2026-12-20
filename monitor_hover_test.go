package main

import "testing"

// 最近采样点：两端钳制、中间四舍五入、单点恒 0。
func TestNearestChartIdx(t *testing.T) {
	cases := []struct {
		x, w float32
		n    int
		want int
	}{
		{0, 200, 30, 0},
		{199, 200, 30, 29},
		{100, 200, 30, 15},
		{-10, 200, 30, 0},
		{500, 200, 30, 29},
		{100, 200, 1, 0},
		{100, 1, 30, 0},
	}
	for _, c := range cases {
		if got := nearestChartIdx(c.x, c.w, c.n); got != c.want {
			t.Errorf("nearestChartIdx(%v,%v,%d)=%d want %d", c.x, c.w, c.n, got, c.want)
		}
	}
}

// 延迟状态色阈值：<200 蓝灰、≥200 橙、≥500 红。
func TestLatencyColor(t *testing.T) {
	if latencyColor(&monView{latKnown: true, latencyMs: 42}) != cChartLatText {
		t.Error("42ms 应蓝灰")
	}
	if latencyColor(&monView{latKnown: true, latencyMs: 310}) != cOrange {
		t.Error("310ms 应橙")
	}
	if latencyColor(&monView{latKnown: true, latencyMs: 640}) != cRed {
		t.Error("640ms 应红")
	}
	if latencyColor(&monView{}) != cChartLatText {
		t.Error("未知应蓝灰")
	}
}
