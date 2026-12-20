package textfile

import "testing"

func TestCheck(t *testing.T) {
	if err := Check([]byte("hello\n世界\n")); err != nil {
		t.Errorf("正常文本被拒: %v", err)
	}
	if err := Check([]byte{}); err != nil {
		t.Errorf("空文件被拒: %v", err)
	}
	if err := Check(make([]byte, MaxSize+1)); err == nil {
		t.Error("超大文件应拒绝")
	}
	if err := Check([]byte{'a', 0, 'b'}); err == nil {
		t.Error("含 NUL 应拒绝")
	}
	if err := Check([]byte{0xff, 0xfe, 'a'}); err == nil {
		t.Error("非 UTF-8 应拒绝")
	}
}

func TestEnding(t *testing.T) {
	cases := map[string]string{
		"a\nb\n":     "LF",
		"a\r\nb\r\n": "CRLF",
		"a\rb\r":     "CR",
		"abc":        "",
		"a\r\nb\n":   "CRLF", // 混合取多数/首个出现的
	}
	for in, want := range cases {
		if got := Ending([]byte(in)); got != want {
			t.Errorf("Ending(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeRestore(t *testing.T) {
	orig := "a\r\nb\r\nc"
	norm := Normalize([]byte(orig))
	if norm != "a\nb\nc" {
		t.Errorf("Normalize = %q", norm)
	}
	if got := string(Restore(norm, "CRLF")); got != orig {
		t.Errorf("Restore CRLF = %q", got)
	}
	if got := string(Restore("a\nb\n", "LF")); got != "a\nb\n" {
		t.Errorf("Restore LF = %q", got)
	}
	if got := string(Restore("a\nb", "")); got != "a\nb" {
		t.Errorf("Restore 无换行 = %q", got)
	}
}
