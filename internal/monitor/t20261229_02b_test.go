package monitor

import (
	"math"
	"strings"
	"testing"
)

const baseSample = "===STAT===\ncpu  100 0 0 100 0 0 0 0 0 0\n===MEM===\nMemTotal: 1000 kB\nMemAvailable: 500 kB\n===LOAD===\n0.1 0.2 0.3 1/2 3\n===UPTIME===\n100 0\n"

func TestParseOnlyLo(t *testing.T) {
	s, err := Parse(baseSample + "===NET===\n lo: 1000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Ifaces) != 1 || s.Ifaces[0].Name != "lo" {
		t.Fatalf("只有 lo 应入 Ifaces: %+v", s.Ifaces)
	}
	if s.NetRx != 0 || s.NetTx != 0 {
		t.Fatalf("lo 不入总量: %d/%d", s.NetRx, s.NetTx)
	}
	// 有 eth0 时 lo 不入 Ifaces（既有口径）
	s, err = Parse(baseSample + "===NET===\n lo: 1000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0\n eth0: 10 0 0 0 0 0 0 0 20 0 0 0 0 0 0 0\n")
	if err != nil || len(s.Ifaces) != 1 || s.Ifaces[0].Name != "eth0" || s.NetRx != 10 {
		t.Fatalf("eth0+lo: %+v err=%v", s.Ifaces, err)
	}
}

func TestParseDFSpacesAndServiceDedupAndDupSection(t *testing.T) {
	out := baseSample + "===NET===\n eth0: 10 0 0 0 0 0 0 0 20 0 0 0 0 0 0 0\n" +
		"===DF===\nFilesystem 1024-blocks Used Available Capacity Mounted on\n" +
		"/dev/my disk 1000 400 600 40% /mnt/my mount\n" +
		"tmpfs 2000 0 2000 0% /\n" +
		"===SVC===\nfoo.service loaded failed failed Foo\nfoo.service loaded active running Foo\nbar.service loaded active running Bar\nbar.service loaded failed failed Bar\n" +
		"===STAT===\ncpu  999 0 0 999 0 0 0 0 0 0\n" // 重复段忽略
	s, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUTotal != 200 {
		t.Fatalf("重复 STAT 段翻倍: %d", s.CPUTotal)
	}
	found := false
	for _, d := range s.Disks {
		if d.Mount == "/mnt/my mount" && d.TotalKB == 1000 && d.UsedKB == 400 {
			found = true
		}
	}
	if !found {
		t.Fatalf("df 空格解析: %+v", s.Disks)
	}
	if len(s.Services) != 2 {
		t.Fatalf("服务去重: %+v", s.Services)
	}
	for _, svc := range s.Services {
		if svc.State != "failed" {
			t.Errorf("failed 应优先: %+v", svc)
		}
	}
}

func TestParseUintSaturate(t *testing.T) {
	if got := parseUint("99999999999999999999999999"); got != math.MaxUint64 {
		t.Fatalf("饱和 = %d", got)
	}
	if got := parseUint("18446744073709551615"); got != math.MaxUint64 {
		t.Fatalf("最大值 = %d", got)
	}
}

func TestParseSysInfoBusyBoxAndNaNAndDup(t *testing.T) {
	out := "===HOST===\nbox\n===UPTIME===\nNaN 0\n===IP===\n" +
		"eth0      Link encap:Ethernet  HWaddr 00:11:22:33:44:55\n" +
		"          inet addr:192.168.1.5  Bcast:192.168.1.255  Mask:255.255.255.0\n" +
		"          inet6 addr: fe80::1/64 Scope:Link\n" +
		"          inet6 addr: 2001:db8::5/64 Scope:Global\n" +
		"lo        Link encap:Local Loopback\n" +
		"          inet addr:127.0.0.1  Mask:255.0.0.0\n" +
		"===IP===\neth0 Link encap:Ethernet\n inet addr:10.0.0.9 Mask:255.0.0.0\n"
	info, err := ParseSysInfo(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Uptime != 0 {
		t.Fatalf("NaN uptime 未净化: %v", info.Uptime)
	}
	var addrs []string
	for _, ip := range info.IPs {
		addrs = append(addrs, ip.Iface+"="+ip.Addr)
	}
	joined := strings.Join(addrs, ",")
	if joined != "eth0=192.168.1.5,eth0=2001:db8::5/64" {
		t.Fatalf("BusyBox ifconfig 解析: %s", joined)
	}
}
