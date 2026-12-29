//go:build windows

package files

import "os"

// hardLinkCount Windows 无 POSIX nlink 语义，跳过硬链接检查。
func hardLinkCount(info os.FileInfo) (uint64, bool) { return 0, false }
