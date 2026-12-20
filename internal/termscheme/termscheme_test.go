package termscheme

import (
	"regexp"
	"testing"
)

var hexRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func TestAllEightSchemes(t *testing.T) {
	want := []string{
		"default", "solarized-dark", "solarized-light", "dracula",
		"one-dark", "gruvbox-dark", "nord", "light",
	}
	all := All()
	if len(all) != len(want) {
		t.Fatalf("共 %d 套， want %d", len(all), len(want))
	}
	seen := map[string]bool{}
	for i, s := range all {
		if s.ID != want[i] {
			t.Errorf("第 %d 套 ID = %q, want %q", i, s.ID, want[i])
		}
		if seen[s.ID] {
			t.Errorf("ID 重复: %q", s.ID)
		}
		seen[s.ID] = true
		if s.Name == "" {
			t.Errorf("%s 没名字", s.ID)
		}
	}
}

func TestAllColorsValidHex(t *testing.T) {
	for _, s := range All() {
		colors := map[string]string{
			"Foreground": s.Foreground, "Background": s.Background,
			"Cursor": s.Cursor, "Selection": s.Selection,
		}
		for name, c := range colors {
			if !hexRe.MatchString(c) {
				t.Errorf("%s %s = %q，不是 #RRGGBB", s.ID, name, c)
			}
		}
		for i, c := range s.Palette {
			if !hexRe.MatchString(c) {
				t.Errorf("%s Palette[%d] = %q，不是 #RRGGBB", s.ID, i, c)
			}
		}
	}
}

func TestDefaultSchemeColors(t *testing.T) {
	d := Lookup("default")
	if d.Foreground != "#D8DEE9" || d.Background != "#23272E" ||
		d.Cursor != "#A8C0E8" || d.Selection != "#36415A" {
		t.Errorf("default 前景/背景/光标/选区 = %+v", d)
	}
	wantPalette := [16]string{
		"#3B4048", "#E06C75", "#98C379", "#E5C07B",
		"#61AFEF", "#C678DD", "#56B6C2", "#D8DEE9",
		"#5A6270", "#F08A93", "#B5D99A", "#F0D29A",
		"#82C4F5", "#D8A6EA", "#7FD1DE", "#FFFFFF",
	}
	if d.Palette != wantPalette {
		t.Errorf("default Palette = %v, want %v", d.Palette, wantPalette)
	}
	if All()[0] != d {
		t.Error("All 第一套应是 default")
	}
}

func TestLookup(t *testing.T) {
	for _, s := range All() {
		if got := Lookup(s.ID); got != s {
			t.Errorf("Lookup(%q) = %+v, want %+v", s.ID, got, s)
		}
	}
	def := Lookup("default")
	for _, id := range []string{"", "bogus", "solarized", "DEFAULT"} {
		if got := Lookup(id); got != def {
			t.Errorf("Lookup(%q) 应回默认，实际 %+v", id, got)
		}
	}
}

func TestAllReturnsCopy(t *testing.T) {
	all := All()
	all[0].ID = "mutated"
	all[0].Palette[0] = "#000000"
	if Lookup("default").Palette[0] == "#000000" || All()[0].ID != "default" {
		t.Error("改 All 返回值不应影响内置数据")
	}
}

func TestEffectiveFollowAppearance(t *testing.T) {
	cases := []struct {
		id     string
		follow bool
		dark   bool
		want   string
	}{
		{"dracula", false, false, "dracula"},
		{"dracula", true, true, "dracula"},
		{"dracula", true, false, "light"},
		{"default", true, false, "light"},
		{"solarized-dark", true, false, "solarized-light"},
		{"solarized-light", true, true, "solarized-dark"},
		{"solarized-light", true, false, "solarized-light"},
		{"light", true, false, "light"},
		{"light", true, true, "default"},
		{"bogus", true, false, "light"},
	}
	for _, c := range cases {
		if got := Effective(c.id, c.follow, c.dark); got != c.want {
			t.Errorf("Effective(%q,%v,%v)=%q want %q", c.id, c.follow, c.dark, got, c.want)
		}
	}
}
