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

func TestFormatJSONText(t *testing.T) {
	// 正常格式化 + 键顺序保留（z 在 a 前面，排完不许变）。
	got, err := formatJSONText(`{"z":1,"a":{"b":[2,3],"c":"x"}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"z\": 1,\n  \"a\": {\n    \"b\": [\n      2,\n      3\n    ],\n    \"c\": \"x\"\n  }\n}"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// 末尾换行保留；已格式化幂等。
	got2, err := formatJSONText(want + "\n")
	if err != nil || got2 != want+"\n" {
		t.Fatalf("idempotent/newline: %q err=%v", got2, err)
	}
	// 数字写法原样（1e3 不变 1000）。
	got3, err := formatJSONText(`{"n":1e3}`)
	if err != nil || got3 != "{\n  \"n\": 1e3\n}" {
		t.Fatalf("number literal: %q err=%v", got3, err)
	}
	// 非法 JSON 报错。
	for _, bad := range []string{`{"a":}`, `{`, ``, `{} {}`, `{"a":1,}`} {
		if _, err := formatJSONText(bad); err == nil {
			t.Errorf("bad json %q: want error", bad)
		}
	}
}

func TestIsJSONFile(t *testing.T) {
	for name, want := range map[string]bool{
		"config.json": true, "CONFIG.JSON": true,
		"config.yaml": false, "config.jsonc": false, "json": false,
	} {
		if got := isJSONFile(name); got != want {
			t.Errorf("%s: got %v want %v", name, got, want)
		}
	}
}
