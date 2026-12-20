package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSchemeConcurrencyDefaults(t *testing.T) {
	d := Default()
	if d.TerminalScheme != "default" || d.TransferConcurrency != 3 {
		t.Errorf("defaults scheme=%q concurrency=%d", d.TerminalScheme, d.TransferConcurrency)
	}
	// 默认值不写进文件
	_, keys := marshalKeys(t, d)
	if !reflect.DeepEqual(keys, []string{"window"}) {
		t.Errorf("全默认只应剩 window，实际 %v", keys)
	}
}

func TestSchemeConcurrencyMarshalNonDefault(t *testing.T) {
	s := Default()
	s.TerminalScheme = "dracula"
	s.TransferConcurrency = 5
	got, keys := marshalKeys(t, s)
	want := []string{"terminalScheme", "transferConcurrency", "window"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	if string(got["terminalScheme"]) != `"dracula"` ||
		string(got["transferConcurrency"]) != "5" {
		t.Errorf("terminalScheme=%s transferConcurrency=%s",
			got["terminalScheme"], got["transferConcurrency"])
	}
}

func TestSchemeConcurrencyRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	want := Default()
	want.TerminalScheme = "nord"
	want.TransferConcurrency = 8
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("round trip got %+v err=%v", got, err)
	}
	// 文件里没这两项时取默认，不读成空串/0
	if err := os.WriteFile(p, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Load(p)
	if err != nil || got.TerminalScheme != "default" || got.TransferConcurrency != 3 {
		t.Errorf("缺失字段应取默认: %+v err=%v", got, err)
	}
}

func TestSchemeConcurrencySanitize(t *testing.T) {
	for in, want := range map[int]int{-3: 1, 0: 1, 1: 1, 3: 3, 8: 8, 9: 8, 100: 8} {
		s := Default()
		s.TransferConcurrency = in
		s.Sanitize()
		if s.TransferConcurrency != want {
			t.Errorf("clamp(%d) = %d, want %d", in, s.TransferConcurrency, want)
		}
	}
	s := Default()
	s.TerminalScheme = ""
	s.Sanitize()
	if s.TerminalScheme != "default" {
		t.Errorf("空 scheme 应拉回 default，实际 %q", s.TerminalScheme)
	}
	// 不校验具体值，未知方案原样保留（termscheme.Lookup 兜底）
	s.TerminalScheme = "bogus-scheme"
	s.Sanitize()
	if s.TerminalScheme != "bogus-scheme" {
		t.Errorf("未知 scheme 不应被改，实际 %q", s.TerminalScheme)
	}
	// JSON 里写 0 也要 clamp 到 1
	p := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(p, []byte(`{"transferConcurrency":0,"terminalScheme":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil || loaded.TransferConcurrency != 1 || loaded.TerminalScheme != "default" {
		t.Errorf("Load sanitize = %+v err=%v", loaded, err)
	}
}
