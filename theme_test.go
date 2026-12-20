package main

import "testing"

// 终端/编辑器自绘滚动条只认主题样式：主题不带细滚动条时轨道默认
// 滑块宽+6=12、滑块居中，压进终端网格盖末列。锁住主题样式与
// 终端内边距的几何：滑块（含拖动变宽 2）不进网格区。
func TestThemeScrollbarClearsTerminalGrid(t *testing.T) {
	light := thinScrollbar.Resolve(appLightTheme)
	dark := thinScrollbar.Resolve(appDarkTheme)
	for name, st := range map[string]struct{ track, thumb float32 }{
		"light": {light.TrackWidth, light.ThumbWidth},
		"dark":  {dark.TrackWidth, dark.ThumbWidth},
	} {
		if st.track != 6 || st.thumb != 4 {
			t.Errorf("%s 主题滚动条应为轨道 6 滑块 4，实际 %v/%v", name, st.track, st.thumb)
		}
		// 滑块左缘距终端右缘：轨道内居中 + 拖动向左变宽 2。
		thumbLeftFromRight := st.track - (st.track-st.thumb)/2 + 2
		// 终端左右内边距 8，网格右缘距终端右缘至少 8。
		if thumbLeftFromRight > 8 {
			t.Errorf("%s 滑块左缘距右缘 %v，压进网格（内边距 8）", name, thumbLeftFromRight)
		}
	}
	if appLightTheme.ScrollbarStyle != thinScrollbar || appDarkTheme.ScrollbarStyle != thinScrollbar {
		t.Error("深浅主题都应带 thinScrollbar，终端滚动条才跟全应用一致")
	}
	a := fakeApp(t)
	if p := a.termOptions().Padding; p.X != 8 || p.Y != 4 {
		t.Errorf("终端内边距应为 X=8 Y=4，实际 %+v", p)
	}
}
