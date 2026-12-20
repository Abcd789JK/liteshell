// Package termscheme 是终端配色方案数据，纯数据无 UI 依赖。
package termscheme

// DefaultID 默认方案的 ID，settings 里存的也是这个字符串。
const DefaultID = "default"

// Scheme 一套终端配色，色值均为 #RRGGBB。
// Palette 是 ANSI 16 色：0-7 普通黑红绿黄蓝紫青白，8-15 对应亮色。
type Scheme struct {
	ID         string
	Name       string
	Foreground string
	Background string
	Cursor     string
	Selection  string
	Palette    [16]string
}

// schemes 内置方案，第一套是默认。色值取各经典配色的公开色板。
var schemes = []Scheme{
	{
		ID: DefaultID, Name: "默认深灰",
		Foreground: "#D8DEE9", Background: "#23272E",
		Cursor: "#A8C0E8", Selection: "#36415A",
		Palette: [16]string{
			"#3B4048", "#E06C75", "#98C379", "#E5C07B",
			"#61AFEF", "#C678DD", "#56B6C2", "#D8DEE9",
			"#5A6270", "#F08A93", "#B5D99A", "#F0D29A",
			"#82C4F5", "#D8A6EA", "#7FD1DE", "#FFFFFF",
		},
	},
	{
		ID: "solarized-dark", Name: "Solarized Dark",
		Foreground: "#839496", Background: "#002B36",
		Cursor: "#93A1A1", Selection: "#073642",
		Palette: [16]string{
			"#073642", "#DC322F", "#859900", "#B58900",
			"#268BD2", "#D33682", "#2AA198", "#EEE8D5",
			"#002B36", "#CB4B16", "#586E75", "#657B83",
			"#839496", "#6C71C4", "#93A1A1", "#FDF6E3",
		},
	},
	{
		ID: "solarized-light", Name: "Solarized Light",
		Foreground: "#657B83", Background: "#FDF6E3",
		Cursor: "#586E75", Selection: "#EEE8D5",
		Palette: [16]string{
			"#073642", "#DC322F", "#859900", "#B58900",
			"#268BD2", "#D33682", "#2AA198", "#EEE8D5",
			"#002B36", "#CB4B16", "#586E75", "#657B83",
			"#839496", "#6C71C4", "#93A1A1", "#FDF6E3",
		},
	},
	{
		ID: "dracula", Name: "Dracula",
		Foreground: "#F8F8F2", Background: "#282A36",
		Cursor: "#F8F8F2", Selection: "#44475A",
		Palette: [16]string{
			"#21222C", "#FF5555", "#50FA7B", "#F1FA8C",
			"#BD93F9", "#FF79C6", "#8BE9FD", "#F8F8F2",
			"#6272A4", "#FF6E6E", "#69FF94", "#FFFFA5",
			"#D6ACFF", "#FF92DF", "#A4FFFF", "#FFFFFF",
		},
	},
	{
		ID: "one-dark", Name: "One Dark",
		Foreground: "#ABB2BF", Background: "#282C34",
		Cursor: "#528BFF", Selection: "#3E4451",
		Palette: [16]string{
			"#282C34", "#E06C75", "#98C379", "#E5C07B",
			"#61AFEF", "#C678DD", "#56B6C2", "#ABB2BF",
			"#5C6370", "#E06C75", "#98C379", "#E5C07B",
			"#61AFEF", "#C678DD", "#56B6C2", "#FFFFFF",
		},
	},
	{
		ID: "gruvbox-dark", Name: "Gruvbox Dark",
		Foreground: "#EBDBB2", Background: "#282828",
		Cursor: "#EBDBB2", Selection: "#504945",
		Palette: [16]string{
			"#282828", "#CC241D", "#98971A", "#D79921",
			"#458588", "#B16286", "#689D6A", "#A89984",
			"#928374", "#FB4934", "#B8BB26", "#FABD2F",
			"#83A598", "#D3869B", "#8EC07C", "#EBDBB2",
		},
	},
	{
		ID: "nord", Name: "Nord",
		Foreground: "#D8DEE9", Background: "#2E3440",
		Cursor: "#D8DEE9", Selection: "#434C5E",
		Palette: [16]string{
			"#3B4252", "#BF616A", "#A3BE8C", "#EBCB8B",
			"#81A1C1", "#B48EAD", "#88C0D0", "#E5E9F0",
			"#4C566A", "#BF616A", "#A3BE8C", "#EBCB8B",
			"#81A1C1", "#B48EAD", "#8FBCBB", "#ECEFF4",
		},
	},
	{
		ID: "light", Name: "浅色",
		Foreground: "#24292F", Background: "#FFFFFF",
		Cursor: "#24292F", Selection: "#B6D6FD",
		Palette: [16]string{
			"#24292F", "#CF222E", "#116329", "#9A6700",
			"#0969DA", "#8250DF", "#1B7C83", "#6E7781",
			"#57606A", "#A40E26", "#1A7F37", "#BF8700",
			"#218BFF", "#A475F9", "#3192AA", "#8C959F",
		},
	},
}

// All 全部内置方案，第一套是默认；返回副本，改了不影响内置数据。
func All() []Scheme {
	return append([]Scheme(nil), schemes...)
}

// Lookup 按 ID 取方案，未知 ID（含空串）返回默认方案。
func Lookup(id string) Scheme {
	for _, s := range schemes {
		if s.ID == id {
			return s
		}
	}
	return schemes[0]
}

// IsLight 浅色方案（跟随外观时浅色外观用它）。
func IsLight(id string) bool { return id == "light" || id == "solarized-light" }

// Effective 跟随外观时的实际方案：浅色外观换浅色配色、深色外观用深色配色；
// Solarized 浅深互换，其余深色方案浅色时用「浅色」，浅色方案深色时回默认深灰。
// 不跟随原样返回所选。
func Effective(id string, follow, dark bool) string {
	id = Lookup(id).ID
	if !follow {
		return id
	}
	if dark {
		switch id {
		case "solarized-light":
			return "solarized-dark"
		case "light":
			return DefaultID
		}
		return id
	}
	switch id {
	case "solarized-dark":
		return "solarized-light"
	case "light", "solarized-light":
		return id
	}
	return "light"
}
