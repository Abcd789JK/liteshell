package textfold

import (
	"strings"
	"testing"
)

// 与 strings.ToLower 参考语义逐对核对：小写化会改变字节长度的字符
// （如 K→k、İ→i）不能被长度预检误判。
func TestFoldMatchesToLowerReference(t *testing.T) {
	corpus := []string{
		"", "a", "A", "k", "K", "K", "i", "İ", "Äpfel", "äpf",
		"ΣΣ", "ς", "σ", "ﬀ", "Config.YAML", "config", "配置", "配置文件",
		"aaab", "AAB", "-x", "1A",
	}
	for _, s := range corpus {
		if got, want := Lower(s), strings.ToLower(s); got != want {
			t.Errorf("Lower(%q)=%q want %q", s, got, want)
		}
		for _, sub := range corpus {
			ls, lsub := strings.ToLower(s), strings.ToLower(sub)
			if got, want := HasPrefixFold(s, sub), strings.HasPrefix(ls, lsub); got != want {
				t.Errorf("HasPrefixFold(%q,%q)=%v want %v", s, sub, got, want)
			}
			if got, want := ContainsFold(s, sub), strings.Contains(ls, lsub); got != want {
				t.Errorf("ContainsFold(%q,%q)=%v want %v", s, sub, got, want)
			}
			want := strings.Compare(ls, lsub)
			if want > 0 {
				want = 1
			} else if want < 0 {
				want = -1
			}
			if got := CompareFold(s, sub); got != want {
				t.Errorf("CompareFold(%q,%q)=%d want %d", s, sub, got, want)
			}
		}
	}
}

func TestContainsFoldBoundaries(t *testing.T) {
	cases := []struct {
		s, sub string
		want   bool
	}{
		{"", "", true},
		{"abc", "", true},
		{"", "a", false},
		{"abc", "abcd", false},
		{"aaab", "AAB", true},   // 部分重叠后命中
		{"aaaa", "aaab", false}, // 反复部分命中不误报
		{"x-Config", "-config", true},
		{"v1Alpha", "1alpha", true},
		{"abcABC", "CAB", true},
		{"k", "K", true}, // 小写化后等长，字节预检不能先拒
		{"i", "İ", true},
		{"ΣΣ", "ς", false}, // ToLower 语义：Σ→σ，与 ς 不同
	}
	for _, c := range cases {
		if got := ContainsFold(c.s, c.sub); got != c.want {
			t.Errorf("ContainsFold(%q,%q)=%v want %v", c.s, c.sub, got, c.want)
		}
	}
}

func TestHasPrefixAndCompareBoundaries(t *testing.T) {
	if !HasPrefixFold("", "") || !HasPrefixFold("abc", "") || HasPrefixFold("", "a") {
		t.Error("HasPrefixFold 空串边界")
	}
	if !HasPrefixFold("k", "K") || !HasPrefixFold("K", "k") {
		t.Error("HasPrefixFold K/k 应互为前缀")
	}
	cases := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"", "a", -1},
		{"a", "", 1},
		{"abc", "ABCD", -1},
		{"ABCD", "abc", 1},
		{"AbC", "aBc", 0},
		{"K", "k", 0},
		{"a2", "a10", 1}, // 字节序，不是自然数序
	}
	for _, c := range cases {
		if got := CompareFold(c.a, c.b); got != c.want {
			t.Errorf("CompareFold(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
	if Lower("") != "" || Lower("123-_.TXT") != "123-_.txt" {
		t.Error("Lower 空串/符号边界")
	}
}
