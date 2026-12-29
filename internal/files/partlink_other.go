//go:build !unix && !windows

package files

import "os"

// hardLinkCount 该平台取不到硬链接数，跳过检查。
func hardLinkCount(info os.FileInfo) (uint64, bool) { return 0, false }
