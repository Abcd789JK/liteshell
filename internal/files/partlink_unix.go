//go:build unix

package files

import (
	"os"
	"syscall"
)

// hardLinkCount 文件硬链接数，取不到返回 ok=false。
func hardLinkCount(info os.FileInfo) (uint64, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint64(st.Nlink), true
	}
	return 0, false
}
