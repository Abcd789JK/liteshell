// Package textfold 是不分配内存的大小写不敏感匹配（ASCII 快路径，
// 非 ASCII 退回 strings.ToLower 语义与原来一致）。
package textfold

import "strings"

func lowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// Lower 小写化：已是小写 ASCII 时原样返回不分配。
func Lower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 || (s[i] >= 'A' && s[i] <= 'Z') {
			return strings.ToLower(s)
		}
	}
	return s
}

// HasPrefixFold s 是否以 prefix 开头（不分大小写）。
func HasPrefixFold(s, prefix string) bool {
	if isASCII(s) && isASCII(prefix) {
		if len(prefix) > len(s) {
			return false
		}
		for i := 0; i < len(prefix); i++ {
			if lowerByte(s[i]) != lowerByte(prefix[i]) {
				return false
			}
		}
		return true
	}
	return strings.HasPrefix(strings.ToLower(s), strings.ToLower(prefix))
}

// ContainsFold s 是否包含 sub（不分大小写）；sub 为空返回 true。
func ContainsFold(s, sub string) bool {
	if sub == "" {
		return true
	}
	// 长度预检只在 ASCII 快路径成立：非 ASCII 小写化会改变字节长度
	// （K→k、İ→i），先按字节拒会误判，退回 ToLower 语义处理。
	if isASCII(s) && isASCII(sub) {
		if len(sub) > len(s) {
			return false
		}
		lo, up := lowerByte(sub[0]), sub[0]
		if up >= 'a' && up <= 'z' {
			up -= 'a' - 'A'
		}
		for i := 0; i+len(sub) <= len(s); {
			// 跳到首字母（大小写两种）下一次出现处
			j1 := strings.IndexByte(s[i:], lo)
			j2 := -1
			if up != lo {
				j2 = strings.IndexByte(s[i:], up)
			}
			j := j1
			if j < 0 || (j2 >= 0 && j2 < j) {
				j = j2
			}
			if j < 0 {
				return false
			}
			i += j
			if i+len(sub) > len(s) {
				return false
			}
			ok := true
			for j := 1; j < len(sub); j++ {
				if lowerByte(s[i+j]) != lowerByte(sub[j]) {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
			i++
		}
		return false
	}
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// CompareFold 不分大小写比较（ASCII 快路径），返回 -1/0/1。
func CompareFold(a, b string) int {
	if isASCII(a) && isASCII(b) {
		n := min(len(a), len(b))
		for i := 0; i < n; i++ {
			la, lb := lowerByte(a[i]), lowerByte(b[i])
			if la != lb {
				if la < lb {
					return -1
				}
				return 1
			}
		}
		switch {
		case len(a) < len(b):
			return -1
		case len(a) > len(b):
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}
