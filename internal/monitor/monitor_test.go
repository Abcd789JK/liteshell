package monitor

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample1 = `===STAT===
cpu  1000 0 500 8000 200 0 100 0 0 0
cpu0 500 0 250 4000 100 0 50 0 0 0
===MEM===
MemTotal:        4048280 kB
MemFree:          200000 kB
MemAvailable:    2024140 kB
===NET===
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1000000    1000    0    0    0     0          0         0  1000000     1000    0    0    0     0       0          0
  eth0: 5000000    5000    0    0    0     0          0         0  2000000     2000    0    0    0     0       0          0
===LOAD===
0.10 0.20 0.30 1/100 12345
===UPTIME===
90061.50 350000.00
===DF===
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/vda1         41943040 12582912  29360128      30% /
`

const sample2 = `===STAT===
cpu  1200 0 600 8800 200 0 100 0 0 0
===MEM===
MemTotal:        4048280 kB
MemAvailable:    1012070 kB
===NET===
    lo: 2000000    2000    0    0    0     0          0         0  2000000     2000    0    0    0     0       0          0
  eth0: 7000000    7000    0    0    0     0          0         0  3000000     3000    0    0    0     0       0          0
===LOAD===
0.40 0.30 0.20 2/110 12399
===UPTIME===
90063.50 350800.00
===DF===
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/vda1         41943040 12582912  29360128      30% /
`

func TestParse(t *testing.T) {
	s, err := Parse(sample1)
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUTotal != 9800 || s.CPUIdle != 8200 {
		t.Errorf("cpu total/idle = %d/%d, want 9800/8200", s.CPUTotal, s.CPUIdle)
	}
	if s.MemTotalKB != 4048280 || s.MemAvailKB != 2024140 {
		t.Errorf("mem = %d/%d", s.MemTotalKB, s.MemAvailKB)
	}
	if s.NetRx != 5000000 || s.NetTx != 2000000 {
		t.Errorf("net = %d/%d, lo 不该算进去", s.NetRx, s.NetTx)
	}
	if s.Load != [3]float64{0.10, 0.20, 0.30} {
		t.Errorf("load = %v", s.Load)
	}
	if s.Uptime != 90061*time.Second+500*time.Millisecond {
		t.Errorf("uptime = %v", s.Uptime)
	}
	if s.DiskTotalKB != 41943040 || s.DiskUsedKB != 12582912 {
		t.Errorf("disk = %d/%d", s.DiskTotalKB, s.DiskUsedKB)
	}
}

func TestRates(t *testing.T) {
	a, _ := Parse(sample1)
	b, _ := Parse(sample2)
	r := Rates(a, b, 2*time.Second)
	// total 差 1100，idle 差 800，忙 300/1100
	if math.Abs(r.CPUPercent-27.2727) > 0.01 {
		t.Errorf("cpu%% = %v", r.CPUPercent)
	}
	if r.RxPerSec != 1000000 || r.TxPerSec != 500000 {
		t.Errorf("net rate = %v/%v", r.RxPerSec, r.TxPerSec)
	}
}

func TestRatesCounterReset(t *testing.T) {
	a, _ := Parse(sample2)
	b, _ := Parse(sample1) // 计数器倒退（重启）
	r := Rates(a, b, 2*time.Second)
	if r.CPUPercent != 0 || r.RxPerSec != 0 || r.TxPerSec != 0 {
		t.Errorf("倒退应归零: %+v", r)
	}
}

func TestParseBad(t *testing.T) {
	if _, err := Parse("hello\n"); err == nil {
		t.Error("缺段应报错")
	}
}

func TestFormat(t *testing.T) {
	if got := Bytes(1536); got != "1.5 KB" {
		t.Errorf("Bytes(1536) = %q", got)
	}
	if got := Bytes(5 << 30); got != "5.0 GB" {
		t.Errorf("Bytes(5GiB) = %q", got)
	}
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{2*24*time.Hour + 3*time.Hour, "2 天 3 小时"},
		{2 * 24 * time.Hour, "2 天"}, // 整天不带 0:00
		{5*time.Hour + 12*time.Minute, "5 小时 12 分"},
		{time.Hour, "1 小时"},
		{42 * time.Minute, "42 分"},
		{0, "0 分"},
	} {
		if got := Duration(tc.d); got != tc.want {
			t.Errorf("Duration(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
	if got := UptimeShort(4*24*time.Hour + 7*time.Hour); got != "4 天" {
		t.Errorf("UptimeShort = %q", got)
	}
	if got := UptimeShort(3661 * time.Second); got != "1 小时 1 分" {
		t.Errorf("UptimeShort = %q", got)
	}
}

const sample3 = `===STAT===
cpu  2000 0 800 16000 200 0 100 0 0 0
===MEM===
MemTotal:         481280 kB
MemAvailable:     380000 kB
SwapTotal:        524288 kB
SwapFree:         524020 kB
===NET===
    lo: 100 1 0 0 0 0 0 0 100 1 0 0 0 0 0 0
  eth0: 9000000 9000 0 0 0 0 0 0 4000000 4000 0 0 0 0 0 0
 docker0: 5000 50 0 0 0 0 0 0 6000 60 0 0 0 0 0 0
===LOAD===
0.07 0.07 0.03 1/100 12345
===UPTIME===
345600.00 1000000.00
===DF===
Filesystem     1024-blocks     Used Available Capacity Mounted on
/dev/vda1          5138024   2400000   2738024      47% /
tmpfs               240640         0    240640       0% /dev/shm
tmpfs                96312      1000     95312       2% /run
devtmpfs            230000         0    230000       0% /dev
/dev/vdb1         10485760   5242880   5242880      50% /data
overlay            5138024   2400000   2738024      47% /var/lib/docker/overlay2/x/merged
proc                    0         0         0        - /proc
/dev/vda1          5138024   2400000   2738024      47% /snap/core
===PAGE===
4096
===PROC===
101 5000 300 4992 worker
102 6000 100 3814 unattended-upgr
103 7000 200 2842 sshd
104 8000 50 2842 systemd-journal
105 9000 10 2842 sshd
106 9500 5 100 cron
`

func TestParseSwapIfacesDisksProcs(t *testing.T) {
	s, err := Parse(sample3)
	if err != nil {
		t.Fatal(err)
	}
	if s.SwapTotalKB != 524288 || s.SwapFreeKB != 524020 {
		t.Errorf("swap = %d/%d", s.SwapTotalKB, s.SwapFreeKB)
	}
	if len(s.Ifaces) != 2 || s.Ifaces[0].Name != "eth0" || s.Ifaces[1].Name != "docker0" {
		t.Errorf("ifaces = %+v", s.Ifaces)
	}
	// 全部挂载都列（tmpfs/devtmpfs/overlay/bind 不过滤不去重），
	// 只有大小为 0 的 proc 不列；/ 在最前，其余按路径排序
	wantMounts := []string{"/", "/data", "/dev", "/dev/shm", "/run",
		"/snap/core", "/var/lib/docker/overlay2/x/merged"}
	if len(s.Disks) != len(wantMounts) {
		t.Fatalf("disks = %+v", s.Disks)
	}
	for i, want := range wantMounts {
		if s.Disks[i].Mount != want {
			t.Errorf("disks[%d] = %q, want %q", i, s.Disks[i].Mount, want)
		}
	}
	if s.Disks[0].AvailKB != 2738024 {
		t.Errorf("avail = %d", s.Disks[0].AvailKB)
	}
	if len(s.Procs) != 6 || s.Procs[0].Name != "worker" {
		t.Fatalf("procs = %+v", s.Procs)
	}
	if s.Procs[0].RSSKB != 4992*4 { // 4992 页 * 4096
		t.Errorf("rssKB = %d", s.Procs[0].RSSKB)
	}
}

func TestTopProcs(t *testing.T) {
	a, _ := Parse(sample3)
	b, _ := Parse(sample3)
	// worker 2 秒用了 40 tick = 0.4 秒 CPU = 20%
	b.Procs[0].Ticks += 40
	top := TopProcs(a, b, 2*time.Second, 5)
	if len(top) != 5 || top[0].Name != "worker" {
		t.Fatalf("top = %+v", top)
	}
	if math.Abs(top[0].CPU-20) > 0.01 {
		t.Errorf("cpu = %v, want 20", top[0].CPU)
	}
	// 首轮（无 prev）CPU 未知
	first := TopProcs(Sample{}, b, 2*time.Second, 5)
	if first[0].CPU != -1 {
		t.Errorf("首轮 cpu = %v, want -1", first[0].CPU)
	}
	// pid 复用（start 不同）不算
	c, _ := Parse(sample3)
	c.Procs[0].Start++
	c.Procs[0].Ticks += 40
	if got := TopProcs(a, c, 2*time.Second, 5)[0].CPU; got != -1 {
		t.Errorf("pid 复用 cpu = %v, want -1", got)
	}
}

// 拆频：快频命令不带 df，慢频和首轮带；快频输出没 DF 段也能解析。
func TestCommandForDiskSplit(t *testing.T) {
	if strings.Contains(CommandFor(false), "df -Pk") {
		t.Error("快频命令不该带 df")
	}
	if !strings.Contains(CommandFor(true), "df -Pk") || !strings.Contains(Command, "df -Pk") {
		t.Error("慢频/首轮命令该带 df")
	}
	fast := strings.Replace(sample3, "===DF===\nFilesystem     1024-blocks     Used Available Capacity Mounted on\n/dev/vda1          5138024   2400000   2738024      47% /\ntmpfs               240640         0    240640       0% /dev/shm\ntmpfs                96312      1000     95312       2% /run\ndevtmpfs            230000         0    230000       0% /dev\n/dev/vdb1         10485760   5242880   5242880      50% /data\noverlay            5138024   2400000   2738024      47% /var/lib/docker/overlay2/x/merged\nproc                    0         0         0        - /proc\n/dev/vda1          5138024   2400000   2738024      47% /snap/core\n", "", 1)
	s, err := Parse(fast)
	if err != nil {
		t.Fatalf("快频输出解析失败: %v", err)
	}
	if s.HasDisk || len(s.Disks) != 0 {
		t.Errorf("快频轮 HasDisk=%v disks=%v, want 无磁盘数据", s.HasDisk, s.Disks)
	}
	full, err := Parse(sample3)
	if err != nil || !full.HasDisk || len(full.Disks) == 0 {
		t.Errorf("全量轮 HasDisk=%v disks=%d err=%v", full.HasDisk, len(full.Disks), err)
	}
}

// 按 CPU 排序：内存最小的 cron CPU 最高也要排第一，不被内存前五挡掉。
func TestTopProcsByCPU(t *testing.T) {
	a, _ := Parse(sample3)
	b, _ := Parse(sample3)
	b.Procs[5].Ticks += 100 // cron 2 秒用 1 秒 CPU = 50%
	b.Procs[0].Ticks += 40  // worker 20%
	top := TopProcsBy(a, b, 2*time.Second, 5, true)
	if len(top) != 5 || top[0].Name != "cron" || top[1].Name != "worker" {
		t.Fatalf("按 CPU top = %+v", top)
	}
	if math.Abs(top[0].CPU-50) > 0.01 {
		t.Errorf("cron cpu = %v, want 50", top[0].CPU)
	}
	// 首轮 CPU 全未知时退回内存序，不乱排。
	first := TopProcsBy(Sample{}, b, 2*time.Second, 5, true)
	if first[0].Name != "worker" || first[0].CPU != -1 {
		t.Errorf("首轮按 CPU = %+v", first[0])
	}
}

func TestIfaceRatesAndPick(t *testing.T) {
	a, _ := Parse(sample3)
	b, _ := Parse(sample3)
	b.Ifaces[0].Rx += 2000000
	b.Ifaces[0].Tx += 1000000
	b.Ifaces[1].Rx += 200
	rates := IfaceRates(a, b, 2*time.Second)
	if rates[0].RxPerSec != 1000000 || rates[0].TxPerSec != 500000 {
		t.Errorf("rates = %+v", rates[0])
	}
	if got := PickIface(rates, ""); got != "eth0" {
		t.Errorf("pick 默认 eth0 = %q", got)
	}
	if got := PickIface(rates, "eth0"); got != "eth0" {
		t.Errorf("pick eth0 = %q", got)
	}
	if got := PickIface(rates, "docker0"); got != "docker0" {
		t.Errorf("pick 指定 = %q", got)
	}
	if got := PickIface(rates, "gone0"); got != "eth0" {
		t.Errorf("pick 不存在应回退 = %q", got)
	}
	// 默认 eth0 不看流量：lo/docker0 流量再大也选 eth0；手动指定不被覆盖。
	lo := []IfaceRate{{Name: "lo", RxPerSec: 9e6, TxPerSec: 9e6}, {Name: "docker0", RxPerSec: 8e6}, {Name: "eth0", RxPerSec: 10}}
	if got := PickIface(lo, "eth0"); got != "eth0" {
		t.Errorf("默认 eth0 不看流量 = %q", got)
	}
	if got := PickIface(lo, "docker0"); got != "docker0" {
		t.Errorf("手动选择不被覆盖 = %q", got)
	}
	// 没有 eth0 回退第一个非 lo；手动选的这台没有也回退，不空白。
	noEth := []IfaceRate{{Name: "lo", RxPerSec: 9e6}, {Name: "ens3", RxPerSec: 10}, {Name: "docker0", RxPerSec: 8e6}}
	if got := PickIface(noEth, "eth0"); got != "ens3" {
		t.Errorf("无 eth0 应回退第一个非 lo = %q", got)
	}
	if got := PickIface(noEth, "wlan0"); got != "ens3" {
		t.Errorf("手动网卡不存在应回退 = %q", got)
	}
	if got := PickIface(lo, "lo"); got != "lo" {
		t.Errorf("手动 lo = %q", got)
	}
	if got := PickIface(lo[:1], "eth0"); got != "lo" {
		t.Errorf("只有 lo = %q", got)
	}
	if got := PickIface(nil, ""); got != "" {
		t.Errorf("空 = %q", got)
	}
}

func TestHistoryRing(t *testing.T) {
	h := NewHistory(3)
	for _, v := range []float64{1, 5, 2, 4} {
		h.Push(v)
	}
	vals := h.Values()
	if len(vals) != 3 || vals[0] != 5 || vals[2] != 4 {
		t.Errorf("vals = %v", vals)
	}
	if h.Max() != 5 {
		t.Errorf("max = %v", h.Max())
	}
	vals[0] = 99 // 副本，改了不影响内部
	if h.Values()[0] != 5 {
		t.Error("Values 应返回副本")
	}
}

func TestLevelAndCompact(t *testing.T) {
	if Level(69.9) != 0 || Level(70) != 1 || Level(89.9) != 1 || Level(90) != 2 {
		t.Error("Level 阈值 70/90")
	}
	cases := map[float64]string{
		0: "0", 268 * 1024: "268K", 98.6 * 1024 * 1024: "98.6M",
		470 * 1024 * 1024: "470M", 2.6 * 1024 * 1024 * 1024: "2.6G",
		8 * 1024 * 1024 * 1024: "8G",
	}
	for in, want := range cases {
		if got := Compact(in); got != want {
			t.Errorf("Compact(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSysInfo(t *testing.T) {
	out := "===HOST===\nserver-1\n===OS===\nPRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nNAME=\"Debian GNU/Linux\"\n===KERNEL===\n6.1.0-31-amd64\n===CPU===\nmodel name\t: Example CPU @ 2.40GHz\n1\n===MEM===\nMemTotal:         481280 kB\n"
	info, err := ParseSysInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Hostname != "server-1" || info.OS != "Debian GNU/Linux 12 (bookworm)" ||
		info.Kernel != "6.1.0-31-amd64" || info.Cores != 1 || info.MemTotalKB != 481280 {
		t.Errorf("info = %+v", info)
	}
	if info.CPUModel != "Example CPU @ 2.40GHz" {
		t.Errorf("cpu = %q", info.CPUModel)
	}
	if _, err := ParseSysInfo("junk"); err == nil {
		t.Error("无有效信息应报错")
	}
}

func TestParseSysInfoFull(t *testing.T) {
	out := "===HOST===\nserver-1\n" +
		"===OS===\nPRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\n" +
		"===KERNEL===\n6.1.0-58-cloud-amd64\n" +
		"===ARCH===\nx86_64\n" +
		"===CPU===\nmodel name\t: Example CPU @ 2.40GHz\n1\n" +
		"===MEM===\nMemTotal:         481280 kB\nSwapTotal:        524284 kB\n" +
		"===UPTIME===\n360061.23 700000.00\n" +
		"===IP===\n2: eth0    inet 192.0.2.20/24 brd 192.0.2.255 scope global eth0\n" +
		"2: eth0    inet6 2001:db8:1::/64 scope global\n" +
		"2: eth0    inet6 fe80::1/64 scope link\n" +
		"===DISK===\nvda 5368709120 disk\nvda1 5367668736 part\n"
	info, err := ParseSysInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Arch != "x86_64" || info.SwapTotalKB != 524284 {
		t.Errorf("arch/swap = %+v", info)
	}
	if info.Uptime.Hours() < 100 || info.Uptime.Hours() > 101 {
		t.Errorf("uptime = %v", info.Uptime)
	}
	if len(info.IPs) != 2 || info.IPs[0].Iface != "eth0" ||
		info.IPs[0].Addr != "192.0.2.20/24" || info.IPs[1].Addr != "2001:db8:1::/64" {
		t.Errorf("ips = %+v", info.IPs)
	}
	if len(info.Disks) != 1 || info.Disks[0].Name != "vda" || info.Disks[0].Bytes != 5368709120 {
		t.Errorf("disks = %+v", info.Disks)
	}
	text := info.Format()
	for _, want := range []string{"主机名", "server-1", "架构", "x86_64", "处理器",
		"1 核", "交换", "IP 地址", "eth0  192.0.2.20/24", "硬盘", "vda"} {
		if !strings.Contains(text, want) {
			t.Errorf("Format 缺 %q:\n%s", want, text)
		}
	}
}

func TestParseSysInfoIPFallback(t *testing.T) {
	// 没有 ip 命令时退回 ifconfig 格式
	out := "===HOST===\nh\n===IP===\neth0: flags=4163<UP>  mtu 1500\n" +
		"        inet 10.0.0.5  netmask 255.255.255.0  broadcast 10.0.0.255\n" +
		"        inet6 fe80::2  prefixlen 64  scopeid 0x20<link>\n" +
		"        inet6 2001:db8::5  prefixlen 64  scopeid 0x0<global>\n"
	info, err := ParseSysInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.IPs) != 2 || info.IPs[0].Addr != "10.0.0.5" || info.IPs[1].Addr != "2001:db8::5" {
		t.Errorf("ips = %+v", info.IPs)
	}
}

func TestDiskSize(t *testing.T) {
	cases := map[float64]string{
		0: "0", 4 * 1024: "4K", 488 * 1024: "488K",
		5 * 1024 * 1024: "5.0M", 10 * 1024 * 1024: "10.0M",
		4.0 * 1024 * 1024 * 1024: "4.0G", 4.8 * 1024 * 1024 * 1024: "4.8G",
		232.9 * 1024 * 1024 * 1024: "232.9G",
	}
	for in, want := range cases {
		if got := DiskSize(in); got != want {
			t.Errorf("DiskSize(%v) = %q, want %q", in, got, want)
		}
	}
}

// 系统信息脚本在缺工具/工具失败时也必须 exit 0，已有字段照常解析。
func TestSysInfoCommandRobust(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("无 sh")
	}
	run := func(env []string) string {
		cmd := exec.Command("sh", "-c", SysInfoCommand)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("脚本应 exit 0，却失败：%v\n%s", err, out)
		}
		return string(out)
	}
	// 本机正常环境：能解析出主机名等字段
	info, err := ParseSysInfo(run(os.Environ()))
	if err != nil || info.Hostname == "" {
		t.Errorf("本机解析 = %+v, err=%v", info, err)
	}
	// PATH 置空：外部命令全缺，仍 exit 0
	run([]string{"PATH=/nonexistent"})
	// ip/lsblk 存在但执行失败（图3 那台的情况），其余字段不受影响
	dir := t.TempDir()
	for _, name := range []string{"ip", "lsblk", "ifconfig"} {
		if err := os.WriteFile(filepath.Join(dir, name),
			[]byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := append([]string{"PATH=" + dir + ":/usr/bin:/bin"}, "HOME="+dir)
	info, err = ParseSysInfo(run(env))
	if err != nil || info.Hostname == "" || len(info.IPs) != 0 {
		t.Errorf("探针失败时解析 = %+v, err=%v", info, err)
	}
	// 缺字段显示 -
	rows := SysInfo{Hostname: "h"}.Rows()
	for _, r := range rows {
		if r[1] == "" {
			t.Errorf("Rows 有空值：%v", rows)
		}
	}
}

// Alpine/BusyBox 样本：ip 无 -o 格式、lsblk 缺失走 /sys/block，
// 对照基准是 alpine-host 那张系统信息图（多网卡、nvme0n1+型号）。
func TestParseSysInfoAlpine(t *testing.T) {
	out := "===HOST===\nalpine-host\n" +
		"===OS===\nNAME=\"Alpine Linux\"\nVERSION_ID=3.25.0\nPRETTY_NAME=\"Alpine Linux v3.25\"\n" +
		"===KERNEL===\n6.6.0-generic\n===ARCH===\nx86_64\n" +
		"===CPU===\nmodel name\t: Example CPU @ 2.00GHz\n4\n" +
		"===MEM===\nMemTotal:        8388608 kB\n" +
		"===UPTIME===\n169200.00 600000.00\n" +
		"===IP===\n" +
		"1: lo: <LOOPBACK,UP> mtu 65536 qdisc noqueue state UNKNOWN\n" +
		"    inet 127.0.0.1/8 scope host lo\n" +
		"2: eth0: <BROADCAST,MULTICAST,UP> mtu 1500 qdisc fq_codel state UP\n" +
		"    inet 192.0.2.170/24 brd 10.0.0.255 scope global eth0\n" +
		"    inet6 fe80::1/64 scope link\n" +
		"3: docker0: <BROADCAST,MULTICAST,UP> mtu 1500 state UP\n" +
		"    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0\n" +
		"4: br-0123456789ab: <BROADCAST,MULTICAST,UP> mtu 1500 state UP\n" +
		"    inet 172.18.0.1/16 brd 172.18.255.255 scope global br-0123456789ab\n" +
		"===DISK===\n" +
		"SYS nvme0n1 488397168 EXAMPLE NVMe 250GB\n" +
		"SYS loop0 0\n"
	info, err := ParseSysInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Hostname != "alpine-host" || info.OS != "Alpine Linux v3.25" ||
		info.Kernel != "6.6.0-generic" || info.Arch != "x86_64" || info.Cores != 4 {
		t.Errorf("info = %+v", info)
	}
	if len(info.IPs) != 3 || info.IPs[0].Addr != "192.0.2.170/24" ||
		info.IPs[1].Iface != "docker0" || info.IPs[2].Iface != "br-0123456789ab" {
		t.Errorf("ips = %+v", info.IPs)
	}
	if len(info.Disks) != 1 || info.Disks[0].Name != "nvme0n1" ||
		info.Disks[0].Model != "EXAMPLE NVMe 250GB" {
		t.Fatalf("disks = %+v", info.Disks)
	}
	text := info.Format()
	for _, want := range []string{"8.0 GB", "交换：-", "nvme0n1", "232.9 GB",
		"EXAMPLE NVMe 250GB", "eth0  192.0.2.170/24", "1 天 23 小时"} {
		if !strings.Contains(text, want) {
			t.Errorf("Format 缺 %q:\n%s", want, text)
		}
	}
	// lsblk 带型号时优先用 lsblk，不和 SYS 行重复
	out2 := "===HOST===\nh\n===DISK===\nvda 5368709120 disk VIRTIO DISK\nSYS vda 10485760 VIRTIO DISK\n"
	info2, err := ParseSysInfo(out2)
	if err != nil || len(info2.Disks) != 1 || info2.Disks[0].Model != "VIRTIO DISK" ||
		info2.Disks[0].Bytes != 5368709120 {
		t.Errorf("lsblk 优先 = %+v err=%v", info2.Disks, err)
	}
}

// 硬盘只列物理整盘：dm-*/loop/zram/分区全过滤，lsblk 与 /sys/block 两路一致。
func TestParseSysInfoDisksPhysicalOnly(t *testing.T) {
	// lsblk 路：dm 的 TYPE 也是 disk，必须靠名字过滤
	out := "===HOST===\nh\n===DISK===\n" +
		"nvme0n1 250059350016 disk EXAMPLE NVMe 250GB\n" +
		"nvme0n1p1 536870912 part\n" +
		"dm-0 8589934592 disk\n" +
		"dm-1 72771174400 disk\n" +
		"loop0 104857600 disk\n" +
		"zram0 2147483648 disk\n" +
		"sda 500107862016 disk ST500LM012\n" +
		"sda1 499000000000 part\n" +
		"mmcblk0 31268536320 disk\n" +
		"mmcblk0p1 268435456 part\n" +
		"xvda 10737418240 disk\n"
	info, err := ParseSysInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range info.Disks {
		names = append(names, d.Name)
	}
	want := []string{"nvme0n1", "sda", "mmcblk0", "xvda"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("lsblk disks = %v, want %v", names, want)
	}
	// /sys/block 兜底路：LXC 里 dm 一串 + 宿主 nvme，只留 nvme
	out2 := "===HOST===\nalpine-host\n===DISK===\n" +
		"SYS dm-0 16777216\nSYS dm-1 142163968\nSYS dm-10 10485760\n" +
		"SYS dm-15 104857600\nSYS loop0 204800\nSYS zram0 4194304\n" +
		"SYS nvme0n1 488397168 EXAMPLE NVMe 250GB\n" +
		"SYS nvme0n1p1 1048576\nSYS ram0 131072\n"
	info2, err := ParseSysInfo(out2)
	if err != nil {
		t.Fatal(err)
	}
	if len(info2.Disks) != 1 || info2.Disks[0].Name != "nvme0n1" ||
		info2.Disks[0].Model != "EXAMPLE NVMe 250GB" {
		t.Errorf("sys disks = %+v", info2.Disks)
	}
	if text := info2.Format(); strings.Contains(text, "dm-") ||
		!strings.Contains(text, "硬盘：nvme0n1  232.9 GB  EXAMPLE NVMe 250GB") {
		t.Errorf("Format 硬盘行不对:\n%s", text)
	}
	// 一块物理盘都没有：硬盘显示 -
	out3 := "===HOST===\nh\n===DISK===\nSYS dm-0 16777216\nSYS loop0 204800\n"
	info3, err := ParseSysInfo(out3)
	if err != nil {
		t.Fatal(err)
	}
	if len(info3.Disks) != 0 || !strings.Contains(info3.Format(), "硬盘：-") {
		t.Errorf("无物理盘 = %+v\n%s", info3.Disks, info3.Format())
	}
}

func TestHistoryResize(t *testing.T) {
	h := NewHistory(5)
	for _, v := range []float64{1, 2, 3, 4, 5} {
		h.Push(v)
	}
	h.Resize(3) // 缩小留最近的
	if vals := h.Values(); len(vals) != 3 || vals[0] != 3 || vals[2] != 5 {
		t.Errorf("缩小后 vals = %v", vals)
	}
	h.Push(6)
	if vals := h.Values(); len(vals) != 3 || vals[0] != 4 || vals[2] != 6 {
		t.Errorf("缩小后 Push vals = %v", vals)
	}
	h.Resize(10) // 放大保留现有，之后能存更多
	for _, v := range []float64{7, 8, 9, 10, 11, 12, 13} {
		h.Push(v)
	}
	if vals := h.Values(); len(vals) != 10 || vals[0] != 4 || vals[9] != 13 {
		t.Errorf("放大后 vals = %v", vals)
	}
	h.Resize(10) // 同容量不动
	if vals := h.Values(); len(vals) != 10 || vals[0] != 4 {
		t.Errorf("同容量 vals = %v", vals)
	}
	for _, cap := range []int{0, -5} { // 下限 1
		h.Resize(cap)
		if vals := h.Values(); len(vals) != 1 {
			t.Errorf("Resize(%d) vals = %v", cap, vals)
		}
		h.Push(14)
		if vals := h.Values(); len(vals) != 1 || vals[0] != 14 {
			t.Errorf("Resize(%d) 后 Push vals = %v", cap, vals)
		}
	}
	empty := NewHistory(3)
	empty.Resize(1)
	empty.Push(1)
	empty.Push(2)
	if vals := empty.Values(); len(vals) != 1 || vals[0] != 2 {
		t.Errorf("空历史 Resize 后 vals = %v", vals)
	}
}

func TestParseServices(t *testing.T) {
	out := "===STAT===\ncpu  1 2 3 4 5\n===MEM===\nMemTotal: 100 kB\nMemAvailable: 50 kB\n" +
		"===NET===\n eth0: 100 0 0 0 0 0 0 0 200 0 0 0 0 0 0 0\n===LOAD===\n0.1 0.2 0.3 1/2 3\n" +
		"===UPTIME===\n100.0 200.0\n===SVC===\n" +
		"ssh.service loaded active running OpenBSD Secure Shell server\n" +
		"bad.service loaded failed failed Bad Service\n" +
		"notaservice loaded active running x\n"
	s, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasServices || len(s.Services) != 2 {
		t.Fatalf("services = %+v", s.Services)
	}
	if s.Services[0].Name != "ssh" || s.Services[0].State != "running" ||
		s.Services[1].Name != "bad" || s.Services[1].State != "failed" {
		t.Fatalf("services = %+v", s.Services)
	}
}
