package settings

import "testing"

// TestDefaultLayout 固定像素默认三栏，小窗口钳小的确切结果。
func TestDefaultLayout(t *testing.T) {
	for _, c := range []struct {
		w, h               int
		left, bottom, tree float32
	}{
		{700, 500, 196, 200, 151},   // 小窗口三栏按比例钳小
		{900, 560, 210, 224, 180},   // 最小窗口，底部钳到窗高 40%
		{1280, 800, 210, 250, 180},  // 固定像素
		{1440, 900, 210, 250, 180},  // 固定像素
		{1680, 1020, 210, 250, 180}, // 默认窗口，与 Default 写的三栏一致
		{2560, 1440, 210, 250, 180}, // 窗口再大三栏不涨，多余全给终端
	} {
		left, bottom, tree := DefaultLayout(c.w, c.h)
		if left != c.left || bottom != c.bottom || tree != c.tree {
			t.Errorf("%dx%d: got %v/%v/%v want %v/%v/%v",
				c.w, c.h, left, bottom, tree, c.left, c.bottom, c.tree)
		}
	}
}

// TestFitToWorkArea 小屏幕上默认窗口钳进工作区，位置也拉回来。
func TestFitToWorkArea(t *testing.T) {
	// 1366×768 屏幕，任务栏占 40 高，工作区 1366×728。
	areas := []Rect{{X: 0, Y: 0, Width: 1366, Height: 728}}
	got := FitToWorkArea(Default().Window, areas, 0)
	if got.Width != 1366 || got.Height != 728 {
		t.Errorf("small screen: got %dx%d want 1366x728", got.Width, got.Height)
	}
	// 有保存位置且探出右下角：大小钳住、位置拉回工作区。
	st := WindowState{X: 1200, Y: 600, HasPos: true, Width: 1440, Height: 900}
	got = FitToWorkArea(st, areas, 0)
	if got.Width != 1366 || got.Height != 728 || got.X != 0 || got.Y != 0 {
		t.Errorf("pos clamp: got %+v", got)
	}
	// 大屏不钳；双屏时按重叠最多的那块算。
	areas = []Rect{{X: 0, Y: 0, Width: 1366, Height: 728},
		{X: 1366, Y: 0, Width: 2560, Height: 1400}}
	st = WindowState{X: 1500, Y: 100, HasPos: true, Width: 1440, Height: 900}
	got = FitToWorkArea(st, areas, 0)
	if got.Width != 1440 || got.Height != 900 || got.X != 1500 || got.Y != 100 {
		t.Errorf("second screen: got %+v", got)
	}
	// 没屏幕信息原样返回。
	if got := FitToWorkArea(st, nil, 0); got != st {
		t.Errorf("no areas: got %+v want %+v", got, st)
	}
}
