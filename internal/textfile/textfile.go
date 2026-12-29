// Package textfile 判断远程文件能不能在应用内编辑，并处理换行风格。
package textfile

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxSize 可编辑的最大文件大小。
const MaxSize = 2 << 20 // 2MB

// Check 文件能不能打开编辑，不能时返回带原因的错误。
func Check(data []byte) error {
	if len(data) > MaxSize {
		return fmt.Errorf("文件 %.1f MB，超过 2 MB，不在应用内打开，请下载后编辑",
			float64(len(data))/(1<<20))
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return fmt.Errorf("看起来是二进制文件（含 NUL 字节），不在应用内打开")
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("不是 UTF-8 文本，不在应用内打开，请下载后编辑")
	}
	return nil
}

// Ending 检测换行风格：CRLF、LF、CR，混合时取占多数的，没有换行返回空。
func Ending(data []byte) string {
	crlf := bytes.Count(data, []byte("\r\n"))
	lf := bytes.Count(data, []byte("\n")) - crlf
	cr := bytes.Count(data, []byte("\r")) - crlf
	switch {
	case crlf == 0 && lf == 0 && cr == 0:
		return ""
	case crlf >= lf && crlf >= cr:
		return "CRLF"
	case lf >= cr:
		return "LF"
	default:
		return "CR"
	}
}

// Normalize 把换行统一成 LF 给编辑器。
func Normalize(data []byte) string {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// Restore 保存时把 LF 还原成原换行风格。
func Restore(text, ending string) []byte {
	switch ending {
	case "CRLF":
		return []byte(strings.ReplaceAll(Normalize([]byte(text)), "\n", "\r\n"))
	case "CR":
		return []byte(strings.ReplaceAll(Normalize([]byte(text)), "\n", "\r"))
	default:
		return []byte(text)
	}
}
