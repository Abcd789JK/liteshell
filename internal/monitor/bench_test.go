package monitor

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// benchSample 造一份接近真实服务器的采样输出：8 核、50 行 meminfo、
// 4 网卡、20 挂载、300 进程。
func benchSample() string {
	var b strings.Builder
	b.WriteString("===STAT===\ncpu  1000 20 3000 900000 500 0 800 0 0 0\n")
	for i := 0; i < 8; i++ {
		fmt.Fprintf(&b, "cpu%d 125 2 375 112500 60 0 100 0 0 0\n", i)
	}
	b.WriteString("intr 123456 0 0 0\nctxt 987654\nbtime 1700000000\nprocesses 12345\n")
	b.WriteString("===MEM===\nMemTotal:       16384000 kB\nMemFree:         1024000 kB\nMemAvailable:    8192000 kB\n")
	for i := 0; i < 45; i++ {
		fmt.Fprintf(&b, "Field%d:          %d kB\n", i, i*1024)
	}
	b.WriteString("SwapTotal:       2097152 kB\nSwapFree:        1048576 kB\n")
	b.WriteString("===NET===\nInter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n")
	b.WriteString("    lo: 12345678   10000    0    0    0     0          0         0 12345678   10000    0    0    0     0       0          0\n")
	for i := 0; i < 4; i++ {
		fmt.Fprintf(&b, "  eth%d: %d   50000    0    0    0     0          0         0 %d   40000    0    0    0     0       0          0\n", i, 100000000+i, 80000000+i)
	}
	b.WriteString("===LOAD===\n0.52 0.58 0.59 1/234 5678\n===UPTIME===\n864000.12 6000000.34\n")
	b.WriteString("===DF===\nFilesystem     1024-blocks    Used Available Capacity Mounted on\n")
	b.WriteString("/dev/sda1        51400000 26000000  25400000      51% /\n")
	for i := 0; i < 19; i++ {
		fmt.Fprintf(&b, "tmpfs             8000000    1000   7999000       1%% /run/mount%d\n", i)
	}
	b.WriteString("===PAGE===\n4096\n===PROC===\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&b, "%d %d %d %d proc-name-%d\n", 1000+i, 500000+i, 10000+i*7, 2000+i*13, i)
	}
	return b.String()
}

func BenchmarkParse(b *testing.B) {
	out := benchSample()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(out); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseSysInfo(b *testing.B) {
	out := "===HOST===\nserver\n===OS===\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"12\"\nPRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\n" +
		"===KERNEL===\n6.1.0-21-amd64\n===ARCH===\nx86_64\n" +
		"===CPU===\nmodel name\t: Example CPU @ 2.40GHz\n16\n" +
		"===MEM===\nMemTotal:       16384000 kB\nSwapTotal:       2097152 kB\n===UPTIME===\n864000.12 6000000.34\n" +
		"===IP===\n2: eth0    inet 192.0.2.10/24 brd 192.0.2.255 scope global eth0\n" +
		"3: eth1    inet 198.51.100.5/24 scope global eth1\n" +
		"===DISK===\nsda 500107862016 disk EXAMPLE SSD 500GB\nsdb 1000204886016 disk EXAMPLE HDD 1TB\n" +
		"SYS sda 976773168 EXAMPLE SSD 500GB\nSYS sdb 1953525168 EXAMPLE HDD 1TB\n"
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ParseSysInfo(out); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTopProcs(b *testing.B) {
	prev, _ := Parse(benchSample())
	cur, _ := Parse(benchSample())
	b.ReportAllocs()
	for b.Loop() {
		_ = TopProcs(prev, cur, 2*time.Second, 5)
	}
}

func BenchmarkHistoryPush(b *testing.B) {
	h := NewHistory(60)
	for i := 0; i < 60; i++ {
		h.Push(float64(i))
	}
	b.ReportAllocs()
	for b.Loop() {
		h.Push(1.5)
		_ = h.Values()
		_ = h.Max()
	}
}
