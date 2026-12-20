package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestBreadcrumbSegs(t *testing.T) {
	cases := map[string][]string{
		"/etc/app/config.yaml": {"/", "etc", "app", "config.yaml"},
		"/config.yaml":         {"/", "config.yaml"},
		"relative.txt":         {"relative.txt"},
		"":                     {""},
	}
	for in, want := range cases {
		got := breadcrumbSegs(in)
		if len(got) != len(want) {
			t.Fatalf("%q: got %v want %v", in, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%q: got %v want %v", in, got, want)
			}
		}
	}
}

func TestLanguageLabel(t *testing.T) {
	if got := languageLabel(nil, "x.unknownext"); got != "纯文本" {
		t.Fatalf("nil lang: %q", got)
	}
	if lang := languageFor("config.yaml"); lang == nil || languageLabel(lang, "config.yaml") == "纯文本" {
		t.Fatalf("yaml lang not labeled: %v", lang)
	}
}

// TestVSCodeThemeTokens 高亮 token 都有色且不加粗（粗细全常规）。
func TestVSCodeThemeTokens(t *testing.T) {
	th := vscodeEditorTheme()
	for _, k := range []editor.TokenKind{
		editor.TokenKeyword, editor.TokenString, editor.TokenComment,
		editor.TokenNumber, editor.TokenFunction, editor.TokenType,
	} {
		if th.Tokens[k].Bold {
			t.Errorf("token %v bold", k)
		}
	}
	if th.Background == th.Text {
		t.Error("background equals text")
	}
}

func TestClampEndDot(t *testing.T) {
	r := ui.Rect{X: 10, Y: 20, W: 100, H: 40}
	if cx, cy := clampEndDot(r, [2]float32{110, 20}); cx != 106 || cy != 24 {
		t.Fatalf("clamp corner: %v %v", cx, cy)
	}
	if cx, cy := clampEndDot(r, [2]float32{50, 40}); cx != 50 || cy != 40 {
		t.Fatalf("inside unchanged: %v %v", cx, cy)
	}
	if cx, _ := clampEndDot(ui.Rect{X: 0, Y: 0, W: 6, H: 40}, [2]float32{6, 20}); cx != 6 {
		t.Fatalf("narrow rect unchanged: %v", cx)
	}
}
