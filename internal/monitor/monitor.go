// Package monitor 解析远程 /proc 采样，算 CPU、网络速率、进程占用等。
package monitor

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CommandFor 一次 exec 拿采样，各段用 ===名字=== 分隔。磁盘变化慢，
// df 只在慢频轮带上（withDisk），快频轮不跑，给小内存机器减负。
// 进程表用一个 awk 扫 /proc/[0-9]*/stat，不 fork 一堆 cat。
func CommandFor(withDisk bool) string {
	df := ""
	if withDisk {
		df = "echo ===DF===; df -Pk; " +
			"echo ===SVC===; systemctl list-units --type=service --state=failed --no-legend --no-pager --plain 2>/dev/null; systemctl list-units --type=service --state=running " +
			"--no-legend --no-pager --plain 2>/dev/null | head -n 500; "
	}
	return "echo ===STAT===; cat /proc/stat; " +
		"echo ===MEM===; cat /proc/meminfo; " +
		"echo ===NET===; cat /proc/net/dev; " +
		"echo ===LOAD===; cat /proc/loadavg; " +
		"echo ===UPTIME===; cat /proc/uptime; " + df +
		"echo ===PAGE===; getconf PAGESIZE 2>/dev/null || echo 4096; " +
		// cat 先读，进程中途消失只少一行；awk 直接开文件遇消失进程会 fatal 截断整段。
		"echo ===PROC===; cat /proc/[0-9]*/stat 2>/dev/null | awk '{i=index($0,\"(\"); j=length($0); " +
		"while(j>i && substr($0,j,1)!=\")\") j--; " +
		"split(substr($0,j+2),f,\" \"); " +
		"if(f[22]>0) print $1, f[20], f[12]+f[13], f[22], substr($0,i+1,j-i-1)}'"
}

// Command 全量采样命令（含磁盘），首轮和慢频轮用。
var Command = CommandFor(true)

// Iface 是一块网卡的累计流量。
type Iface struct {
	Name   string
	Rx, Tx uint64
}

// Proc 是一个进程的采样，CPU 由 TopProcs 两次采样差值算（-1 为未知）。
type Proc struct {
	PID   int
	Name  string
	Ticks uint64 // utime+stime，单位时钟 tick（100/秒）
	Start uint64 // starttime，防 pid 复用认错
	RSSKB uint64
	CPU   float64
}

// Disk 是一个挂载点（df 全部列出，不过滤伪文件系统）。
type Disk struct {
	Mount           string
	TotalKB, UsedKB uint64
	AvailKB         uint64
}

// Service 是一个 systemd 服务的状态（running/failed）。
type Service struct {
	Name  string // 去掉 .service 后缀
	State string
}

// Sample 是一次采样的原始计数。
type Sample struct {
	CPUTotal, CPUIdle       uint64
	MemTotalKB, MemAvailKB  uint64
	SwapTotalKB, SwapFreeKB uint64
	NetRx, NetTx            uint64 // 非 lo 网卡合计
	Ifaces                  []Iface
	Load                    [3]float64
	Uptime                  time.Duration
	DiskTotalKB, DiskUsedKB uint64 // 根目录
	Disks                   []Disk
	HasDisk                 bool // 本轮带了 DF 段（快频轮没有，沿用上次）
	Services                []Service
	HasServices             bool // 本轮带了 SVC 段
	Procs                   []Proc
	PageSize                uint64
}

// scanField 从 s[i:] 取下一个空白分隔字段，返回字段与下一位置；
// 没有字段返回空串与 len(s)。手动扫避免 strings.Fields 每行分配切片，
// 监控每 2 秒解析一次、进程多时几百行。
func scanField(s string, i int) (string, int) {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	j := i
	for j < len(s) && s[j] != ' ' && s[j] != '\t' {
		j++
	}
	return s[i:j], j
}

// parseUint 解析无符号整数，溢出饱和到 MaxUint64 不回绕成小值。
func parseUint(s string) uint64 {
	var n uint64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		d := uint64(s[i] - '0')
		if n > (math.MaxUint64-d)/10 {
			return math.MaxUint64
		}
		n = n*10 + d
	}
	return n
}

func satAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

func satMul(a, b uint64) uint64 {
	if a != 0 && b > math.MaxUint64/a {
		return math.MaxUint64
	}
	return a * b
}

// Parse 解析 Command 的输出。
func Parse(out string) (Sample, error) {
	s := Sample{PageSize: 4096, Ifaces: make([]Iface, 0, 4),
		Disks: make([]Disk, 0, 16), Procs: make([]Proc, 0, 256)}
	section := ""
	seen := 0 // 位掩码：STAT/MEM/NET/LOAD/UPTIME（DF 慢频才有，不算必需）
	seenSections := map[string]bool{}
	var loIface *Iface // lo 先留着：只有 lo 时入 Ifaces（不入总量）
	type rawProc struct {
		pid, start, ticks, pages uint64
		name                     string
	}
	raw := make([]rawProc, 0, 256)
	for len(out) > 0 {
		line := out
		if i := strings.IndexByte(out, '\n'); i >= 0 {
			line, out = out[:i], out[i+1:]
		} else {
			out = ""
		}
		line = strings.TrimRight(line, " \t\r")
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "===") && strings.HasSuffix(trimmed, "===") && len(trimmed) > 6 {
			section = trimmed[3 : len(trimmed)-3]
			if seenSections[section] {
				section = "" // 重复段忽略，防计数翻倍/列表重复
				continue
			}
			seenSections[section] = true
			switch section {
			case "STAT":
				seen |= 1
			case "MEM":
				seen |= 2
			case "NET":
				seen |= 4
			case "LOAD":
				seen |= 8
			case "UPTIME":
				seen |= 16
			case "DF":
				s.HasDisk = true
			case "SVC":
				s.HasServices = true
			}
			continue
		}
		switch section {
		case "STAT":
			if !strings.HasPrefix(trimmed, "cpu ") {
				continue
			}
			rest, idx := trimmed[3:], 0
			for i := 0; ; i++ {
				var f string
				f, idx = scanField(rest, idx)
				if f == "" {
					break
				}
				n := parseUint(f)
				if i < 8 { // guest/guest_nice 已计入 user/nice，不重复加
					s.CPUTotal = satAdd(s.CPUTotal, n)
				}
				if i == 3 || i == 4 { // idle + iowait
					s.CPUIdle = satAdd(s.CPUIdle, n)
				}
			}
		case "MEM":
			var dst *uint64
			switch {
			case strings.HasPrefix(trimmed, "MemTotal:"):
				dst = &s.MemTotalKB
			case strings.HasPrefix(trimmed, "MemAvailable:"):
				dst = &s.MemAvailKB
			case strings.HasPrefix(trimmed, "SwapTotal:"):
				dst = &s.SwapTotalKB
			case strings.HasPrefix(trimmed, "SwapFree:"):
				dst = &s.SwapFreeKB
			default:
				continue
			}
			_, idx := scanField(trimmed, 0)
			f, _ := scanField(trimmed, idx)
			*dst = parseUint(f)
		case "NET":
			name, rest, ok := strings.Cut(trimmed, ":")
			if !ok || strings.ContainsAny(name, " |") {
				continue
			}
			idx := 0
			var rx, tx uint64
			for i := 0; i < 9; i++ {
				var f string
				f, idx = scanField(rest, idx)
				if f == "" {
					rx, tx = 0, 0
					break
				}
				if i == 0 {
					rx = parseUint(f)
				} else if i == 8 {
					tx = parseUint(f)
				}
			}
			if name == "lo" {
				loIface = &Iface{Name: name, Rx: rx, Tx: tx}
				continue // lo 不入总量；只有 lo 时段末补进 Ifaces
			}
			s.NetRx = satAdd(s.NetRx, rx)
			s.NetTx = satAdd(s.NetTx, tx)
			if len(s.Ifaces) < 1024 {
				s.Ifaces = append(s.Ifaces, Iface{Name: name, Rx: rx, Tx: tx})
			}
		case "LOAD":
			idx := 0
			for i := 0; i < 3; i++ {
				var f string
				f, idx = scanField(trimmed, idx)
				v, _ := strconv.ParseFloat(f, 64)
				if v >= 0 && v < 1e6 {
					s.Load[i] = v
				}
			}
		case "UPTIME":
			f, _ := scanField(trimmed, 0)
			sec, _ := strconv.ParseFloat(f, 64)
			if sec >= 0 && sec < 1e12 {
				s.Uptime = time.Duration(sec * float64(time.Second))
			}
		case "DF":
			if strings.HasPrefix(trimmed, "Filesystem") {
				continue
			}
			// 文件系统名和挂载点都可含空格：以 Capacity 列（NN% 或 -）
			// 为锚点定位，其前三列是 blocks/used/avail，其后原文是挂载点。
			total, used, avail, mount, ok := parseDFLine(trimmed)
			if !ok {
				continue
			}
			if mount == "/" {
				s.DiskTotalKB, s.DiskUsedKB = total, used
			}
			if total == 0 { // proc 这类大小为 0 的不列
				continue
			}
			if len(s.Disks) < 1024 {
				s.Disks = append(s.Disks, Disk{Mount: mount, TotalKB: total, UsedKB: used, AvailKB: avail})
			}
		case "PAGE":
			if n := parseUint(trimmed); n > 0 {
				s.PageSize = n
			}
		case "SVC":
			// 行格式: name.service loaded active running 描述...
			name, idx := scanField(trimmed, 0)
			if !strings.HasSuffix(name, ".service") {
				continue
			}
			var load, active, sub string
			load, idx = scanField(trimmed, idx)
			active, idx = scanField(trimmed, idx)
			sub, _ = scanField(trimmed, idx)
			_ = load
			state := sub
			if active == "failed" || sub == "failed" {
				state = "failed"
			}
			svcName := strings.TrimSuffix(name, ".service")
			dup := false
			for i := range s.Services {
				if s.Services[i].Name == svcName {
					if state == "failed" { // failed 优先，不被 running 盖掉
						s.Services[i].State = "failed"
					}
					dup = true
					break
				}
			}
			if dup || len(s.Services) >= 500 {
				continue
			}
			s.Services = append(s.Services, Service{Name: svcName, State: state})
		case "PROC":
			idx := 0
			var nums [4]uint64
			ok := true
			for i := 0; i < 4; i++ {
				var f string
				f, idx = scanField(trimmed, idx)
				if f == "" {
					ok = false
					break
				}
				nums[i] = parseUint(f)
			}
			if !ok {
				continue
			}
			name := strings.TrimLeft(trimmed[idx:], " \t")
			if name == "" {
				continue
			}
			if len(raw) < 100000 {
				raw = append(raw, rawProc{nums[0], nums[1], nums[2], nums[3], name})
			}
		}
	}
	for i, need := range []string{"STAT", "MEM", "NET", "LOAD", "UPTIME"} {
		if seen&(1<<i) == 0 {
			return s, fmt.Errorf("采样缺 %s 段（不是 Linux？）", need)
		}
	}
	if s.CPUTotal == 0 || s.MemTotalKB == 0 {
		return s, fmt.Errorf("采样数据不完整")
	}
	if len(s.Ifaces) == 0 && loIface != nil {
		s.Ifaces = append(s.Ifaces, *loIface) // 只有 lo 也要有网卡可显示
	}
	sort.Slice(s.Disks, func(i, j int) bool {
		if (s.Disks[i].Mount == "/") != (s.Disks[j].Mount == "/") {
			return s.Disks[i].Mount == "/"
		}
		return s.Disks[i].Mount < s.Disks[j].Mount
	})
	for _, r := range raw {
		s.Procs = append(s.Procs, Proc{
			PID: int(r.pid), Name: r.name, Ticks: r.ticks, Start: r.start,
			RSSKB: satMul(r.pages, s.PageSize) / 1024, CPU: -1,
		})
	}
	return s, nil
}

// parseDFLine 解析 df -Pk 一行：找第一个 Capacity 锚点（纯数字% 或 -），
// 要求其前至少有三列纯数字（blocks/used/avail），其后非空原文为挂载点。
func parseDFLine(line string) (total, used, avail uint64, mount string, ok bool) {
	type tok struct {
		text string
		end  int
	}
	var toks []tok
	for i := 0; ; {
		f, idx := scanField(line, i)
		if f == "" {
			break
		}
		toks = append(toks, tok{f, idx})
		i = idx
	}
	isNum := func(t string) bool {
		if t == "" {
			return false
		}
		for j := 0; j < len(t); j++ {
			if t[j] < '0' || t[j] > '9' {
				return false
			}
		}
		return true
	}
	for i := 4; i < len(toks); i++ {
		capacity := toks[i].text
		if capacity != "-" && !(strings.HasSuffix(capacity, "%") && isNum(capacity[:len(capacity)-1])) {
			continue
		}
		if !isNum(toks[i-3].text) || !isNum(toks[i-2].text) || !isNum(toks[i-1].text) {
			continue
		}
		mount = strings.TrimLeft(line[toks[i].end:], " \t")
		if mount == "" {
			continue
		}
		return parseUint(toks[i-3].text), parseUint(toks[i-2].text),
			parseUint(toks[i-1].text), mount, true
	}
	return 0, 0, 0, "", false
}

// Rate 是两次采样之间的速率。
type Rate struct {
	CPUPercent float64
	RxPerSec   float64
	TxPerSec   float64
}

// Rates 算速率；计数器倒退（重启/溢出）归零，不出负数。
func Rates(prev, cur Sample, dt time.Duration) Rate {
	var r Rate
	if dt <= 0 {
		return r
	}
	if cur.CPUTotal > prev.CPUTotal {
		total := cur.CPUTotal - prev.CPUTotal
		idle := uint64(0)
		if cur.CPUIdle > prev.CPUIdle {
			idle = cur.CPUIdle - prev.CPUIdle
		}
		if idle > total {
			idle = total
		}
		r.CPUPercent = float64(total-idle) / float64(total) * 100
	}
	if cur.NetRx >= prev.NetRx {
		r.RxPerSec = float64(cur.NetRx-prev.NetRx) / dt.Seconds()
	}
	if cur.NetTx >= prev.NetTx {
		r.TxPerSec = float64(cur.NetTx-prev.NetTx) / dt.Seconds()
	}
	return r
}

// IfaceRate 是一块网卡的速率。
type IfaceRate struct {
	Name               string
	RxPerSec, TxPerSec float64
}

// IfaceRates 按网卡算速率，顺序与 cur.Ifaces 一致。
func IfaceRates(prev, cur Sample, dt time.Duration) []IfaceRate {
	old := map[string]Iface{}
	for _, i := range prev.Ifaces {
		old[i.Name] = i
	}
	out := make([]IfaceRate, 0, len(cur.Ifaces))
	for _, i := range cur.Ifaces {
		r := IfaceRate{Name: i.Name}
		if p, ok := old[i.Name]; ok && dt > 0 {
			if i.Rx >= p.Rx {
				r.RxPerSec = float64(i.Rx-p.Rx) / dt.Seconds()
			}
			if i.Tx >= p.Tx {
				r.TxPerSec = float64(i.Tx-p.Tx) / dt.Seconds()
			}
		}
		out = append(out, r)
	}
	return out
}

// PickIface 选要显示的网卡：手动选的在就用它；不在（或没选）默认
// eth0；没有 eth0 回退第一个非 lo 网卡，只有 lo 时用 lo。
func PickIface(rates []IfaceRate, want string) string {
	for _, r := range rates {
		if want != "" && r.Name == want {
			return want
		}
	}
	for _, r := range rates {
		if r.Name == "eth0" {
			return "eth0"
		}
	}
	for _, r := range rates {
		if r.Name != "lo" {
			return r.Name
		}
	}
	if len(rates) > 0 {
		return rates[0].Name
	}
	return ""
}

// TopProcs 按内存降序取前 n 个，CPU 用两次采样差值（tick 100/秒）。
func TopProcs(prev, cur Sample, dt time.Duration, n int) []Proc {
	return TopProcsBy(prev, cur, dt, n, false)
}

// TopProcsBy 取前 n 个进程：byCPU 为真按 CPU 降序，否则按内存降序。
// 按内存时只选前 n 不全排序，CPU 只给选中的在 prev 里线性找；
// 按 CPU 时先给全部进程算 CPU 再选，免得漏掉内存小但 CPU 高的。
func TopProcsBy(prev, cur Sample, dt time.Duration, n int, byCPU bool) []Proc {
	if n < 0 {
		n = 0
	}
	if n > len(cur.Procs) {
		n = len(cur.Procs) // API 上限：防天文数字 n 撑爆分配
	}
	procs := cur.Procs
	if byCPU {
		procs = make([]Proc, len(cur.Procs))
		copy(procs, cur.Procs)
		old := make(map[[2]uint64]uint64, len(prev.Procs))
		for _, p := range prev.Procs {
			old[[2]uint64{uint64(p.PID), p.Start}] = p.Ticks
		}
		for i := range procs {
			procs[i].CPU = -1
			if ticks, ok := old[[2]uint64{uint64(procs[i].PID), procs[i].Start}]; ok &&
				dt > 0 && procs[i].Ticks >= ticks {
				procs[i].CPU = float64(procs[i].Ticks-ticks) / 100 / dt.Seconds() * 100
			}
		}
	}
	less := func(a, b Proc) bool { // a 是否排在 b 前
		if byCPU && a.CPU != b.CPU {
			return a.CPU > b.CPU // 未知 -1 自然排最后
		}
		if a.RSSKB != b.RSSKB {
			return a.RSSKB > b.RSSKB
		}
		return a.Name < b.Name
	}
	top := make([]Proc, 0, n)
	for _, p := range procs {
		if len(top) == n {
			if n == 0 || !less(p, top[n-1]) {
				continue
			}
			top = top[:n-1]
		}
		i := len(top)
		top = append(top, p)
		for i > 0 && less(top[i], top[i-1]) {
			top[i], top[i-1] = top[i-1], top[i]
			i--
		}
	}
	if byCPU {
		return top
	}
	for i := range top {
		top[i].CPU = -1
		if dt <= 0 {
			continue
		}
		for _, p := range prev.Procs {
			if p.PID == top[i].PID && p.Start == top[i].Start {
				if top[i].Ticks >= p.Ticks {
					top[i].CPU = float64(top[i].Ticks-p.Ticks) / 100 / dt.Seconds() * 100
				}
				break
			}
		}
	}
	return top
}

// History 是定长历史序列（环形缓冲），满了覆盖最旧的，Push O(1) 不复制。
type History struct {
	cap  int
	vals []float64 // 环形存储，head 是最旧元素下标
	head int
	n    int
}

func NewHistory(cap int) *History {
	if cap < 1 {
		cap = 1
	}
	if cap > 1<<20 {
		cap = 1 << 20 // API 上限
	}
	return &History{cap: cap, vals: make([]float64, cap)}
}

// Resize 改容量（下限 1）：缩小只留最近的值，放大保留现有值、之后能存更多。
func (h *History) Resize(cap int) {
	if cap < 1 {
		cap = 1
	}
	if cap > 1<<20 {
		cap = 1 << 20
	}
	if cap == h.cap {
		return
	}
	old := h.Values()
	if len(old) > cap {
		old = old[len(old)-cap:]
	}
	h.cap = cap
	h.vals = make([]float64, cap)
	copy(h.vals, old)
	h.head = 0
	h.n = len(old)
}

func (h *History) Push(v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	if h.n < h.cap {
		h.vals[(h.head+h.n)%h.cap] = v
		h.n++
		return
	}
	h.vals[h.head] = v
	h.head = (h.head + 1) % h.cap
}

// Values 按旧到新返回副本。
func (h *History) Values() []float64 {
	out := make([]float64, h.n)
	for i := 0; i < h.n; i++ {
		out[i] = h.vals[(h.head+i)%h.cap]
	}
	return out
}

func (h *History) Max() float64 {
	m := 0.0
	for i := 0; i < h.n; i++ {
		if v := h.vals[i]; v > m {
			m = v
		}
	}
	return m
}

// Level 占用等级：0 低、1 中、2 高（70/90 阈值）。
func Level(pct float64) int {
	if math.IsNaN(pct) {
		return 0
	}
	switch {
	case pct >= 90:
		return 2
	case pct >= 70:
		return 1
	default:
		return 0
	}
}

// Bytes 把字节数写成 1.5 KB 这样。
func Bytes(n float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f B", n)
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}

// Compact 紧凑写法：98.6M、470M、2.6G、268K。
func Compact(n float64) string {
	units := []string{"", "K", "M", "G", "T"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 {
		if n >= 1023.5 {
			return "1K"
		}
		return fmt.Sprintf("%.0f", n)
	}
	if n >= 1023.5 && i < len(units)-1 {
		return "1" + units[i+1]
	}
	if n < 100 {
		return strings.TrimSuffix(fmt.Sprintf("%.1f", n), ".0") + units[i]
	}
	return fmt.Sprintf("%.0f%s", n, units[i])
}

// DiskSize 磁盘表写法：4.0G、10.0M 一位小数，K 以下整数（488K、4K）。
func DiskSize(n float64) string {
	units := []string{"", "K", "M", "G", "T"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i < 2 {
		return fmt.Sprintf("%.0f%s", n, units[i])
	}
	return fmt.Sprintf("%.1f%s", n, units[i])
}

// Duration 把运行时长写成人话：2 天 3 小时、5 小时 12 分，0 值省略。
func Duration(d time.Duration) string {
	totalMin := int(d.Minutes())
	days, rem := totalMin/(24*60), totalMin%(24*60)
	hours, mins := rem/60, rem%60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case days > 0:
		return fmt.Sprintf("%d 天", days)
	case hours > 0 && mins > 0:
		return fmt.Sprintf("%d 小时 %d 分", hours, mins)
	case hours > 0:
		return fmt.Sprintf("%d 小时", hours)
	default:
		return fmt.Sprintf("%d 分", mins)
	}
}

// UptimeShort 监控列简洁写法：满一天只写天数，不满一天同 Duration。
func UptimeShort(d time.Duration) string {
	if days := int(d.Hours()) / 24; days > 0 {
		return fmt.Sprintf("%d 天", days)
	}
	return Duration(d)
}

// SysInfoCommand 点「系统信息」时一次拉取。每个探针失败只空该字段，
// 脚本整体必须 exit 0：缺 ip/lsblk/ifconfig、BusyBox 差异都不能全盘失败。
const SysInfoCommand = "echo ===HOST===; hostname 2>/dev/null || true; " +
	"echo ===OS===; cat /etc/os-release 2>/dev/null || true; " +
	"echo ===KERNEL===; uname -r 2>/dev/null || true; " +
	"echo ===ARCH===; uname -m 2>/dev/null || true; " +
	"echo ===CPU===; awk '/^model name|^Model|^Hardware/{print; exit}' /proc/cpuinfo 2>/dev/null || true; " +
	"awk '/^processor/{n++} END{print n+0}' /proc/cpuinfo 2>/dev/null || true; " +
	"echo ===MEM===; grep -E '^(MemTotal|SwapTotal):' /proc/meminfo 2>/dev/null || true; " +
	"echo ===UPTIME===; cat /proc/uptime 2>/dev/null || true; " +
	"echo ===IP===; ip -o addr show scope global 2>/dev/null || ip addr show 2>/dev/null || ifconfig 2>/dev/null || true; " +
	"echo ===DISK===; lsblk -bdn -o NAME,SIZE,TYPE,MODEL 2>/dev/null || true; " +
	"for d in /sys/block/*; do n=${d##*/}; case $n in loop*|ram*|dm-*|zram*) continue;; esac; " +
	"echo \"SYS $n $(cat $d/size 2>/dev/null) $(cat $d/device/model 2>/dev/null)\"; done 2>/dev/null || true; " +
	"true"

// IPAddr 是一块网卡的一个地址（带掩码位数，ifconfig 兜底时没有）。
type IPAddr struct {
	Iface string
	Addr  string
}

// isPhysicalDisk 只认物理整盘：nvme/sd/hd/vd/xvd/mmcblk。
// dm-*（LVM 卷）、loop、zram、分区（nvme0n1p1、sda1）都不是。
func isPhysicalDisk(name string) bool {
	rest := func(prefix string) (string, bool) {
		return strings.TrimPrefix(name, prefix), strings.HasPrefix(name, prefix)
	}
	digits := func(s string) bool {
		if s == "" {
			return false
		}
		for _, c := range s {
			if c < '0' || c > '9' {
				return false
			}
		}
		return true
	}
	letters := func(s string) bool {
		if s == "" {
			return false
		}
		for _, c := range s {
			if c < 'a' || c > 'z' {
				return false
			}
		}
		return true
	}
	if s, ok := rest("nvme"); ok { // nvme0n1，排除 nvme0n1p1
		ctrl, ns, found := strings.Cut(s, "n")
		return found && digits(ctrl) && digits(ns)
	}
	if s, ok := rest("mmcblk"); ok { // mmcblk0，排除 mmcblk0p1/boot0
		return digits(s)
	}
	for _, p := range []string{"xvd", "sd", "hd", "vd"} { // sda，排除 sda1
		if s, ok := rest(p); ok {
			return letters(s)
		}
	}
	return false
}

// SysDisk 是一块物理硬盘。
type SysDisk struct {
	Name  string
	Bytes uint64
	Model string // 可能为空
}

// SysInfo 是系统信息弹窗的内容。
type SysInfo struct {
	Hostname    string
	OS          string
	Kernel      string
	Arch        string
	CPUModel    string
	Cores       int
	MemTotalKB  uint64
	SwapTotalKB uint64
	Uptime      time.Duration
	IPs         []IPAddr
	Disks       []SysDisk
}

// ParseSysInfo 解析 SysInfoCommand 的输出。
func ParseSysInfo(out string) (SysInfo, error) {
	var info SysInfo
	section := ""
	name, version := "", ""
	lastIface := "" // ifconfig/ip addr 格式里地址行不带网卡名，记上一行
	var sysDisks []SysDisk
	seenSections := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "===") && strings.HasSuffix(line, "===") {
			section = strings.Trim(line, "=")
			if seenSections[section] {
				section = "" // 重复段忽略（防 IP/磁盘重复、字段被后段覆盖）
			}
			seenSections[section] = true
			lastIface = ""
			continue
		}
		if line == "" {
			continue
		}
		switch section {
		case "HOST":
			if info.Hostname == "" {
				info.Hostname = line
			}
		case "OS":
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			v = strings.Trim(v, `"`)
			switch k {
			case "PRETTY_NAME":
				info.OS = v
			case "NAME":
				name = v
			case "VERSION_ID":
				version = v
			}
		case "KERNEL":
			if info.Kernel == "" {
				info.Kernel = line
			}
		case "ARCH":
			if info.Arch == "" {
				info.Arch = line
			}
		case "CPU":
			if n, err := strconv.Atoi(line); err == nil {
				info.Cores = n
			} else if _, v, ok := strings.Cut(line, ":"); ok && info.CPUModel == "" {
				info.CPUModel = strings.TrimSpace(v)
			}
		case "MEM":
			f := strings.Fields(line)
			if len(f) >= 2 {
				switch f[0] {
				case "MemTotal:":
					info.MemTotalKB, _ = strconv.ParseUint(f[1], 10, 64)
				case "SwapTotal:":
					info.SwapTotalKB, _ = strconv.ParseUint(f[1], 10, 64)
				}
			}
		case "UPTIME":
			f := strings.Fields(line)
			if len(f) >= 1 && info.Uptime == 0 {
				sec, _ := strconv.ParseFloat(f[0], 64)
				// NaN/Inf/负数/天文数字净化为 0，不转出溢出的 Duration。
				if sec >= 0 && sec < 1e12 && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
					info.Uptime = time.Duration(sec * float64(time.Second))
				}
			}
		case "IP":
			if ip, ok := parseIPLine(line, &lastIface); ok && len(info.IPs) < 256 {
				dup := false
				for _, old := range info.IPs {
					if old == ip {
						dup = true
						break
					}
				}
				if !dup {
					info.IPs = append(info.IPs, ip)
				}
			}
		case "DISK":
			f := strings.Fields(line)
			if len(f) >= 3 && f[0] == "SYS" {
				// /sys/block 兜底：SYS 名字 扇区数(512B) 型号...
				sectors, _ := strconv.ParseUint(f[2], 10, 64)
				if sectors > 0 && isPhysicalDisk(f[1]) && len(sysDisks) < 256 {
					sysDisks = append(sysDisks, SysDisk{
						Name: f[1], Bytes: satMul(sectors, 512),
						Model: strings.Join(f[3:], " "),
					})
				}
			} else if len(f) >= 3 && f[2] == "disk" && isPhysicalDisk(f[0]) {
				n, _ := strconv.ParseUint(f[1], 10, 64)
				if n > 0 && len(info.Disks) < 256 {
					info.Disks = append(info.Disks, SysDisk{
						Name: f[0], Bytes: n, Model: strings.Join(f[3:], " "),
					})
				}
			}
		}
	}
	if len(info.Disks) == 0 { // lsblk 不可用时用 /sys/block 的
		info.Disks = sysDisks
	}
	if info.OS == "" && name != "" {
		info.OS = strings.TrimSpace(name + " " + version)
	}
	if info.Hostname == "" && info.OS == "" && info.Kernel == "" {
		return info, fmt.Errorf("没拿到系统信息（不是 Linux？）")
	}
	return info, nil
}

// parseIPLine 解析 ip -o addr 或 ifconfig 的一行地址，只留 global 的。
func parseIPLine(line string, lastIface *string) (IPAddr, bool) {
	f := strings.Fields(line)
	// ip -o: "2: eth0    inet 1.2.3.4/24 brd ... scope global eth0"
	if len(f) >= 4 && strings.HasSuffix(f[0], ":") && (f[2] == "inet" || f[2] == "inet6") {
		if !strings.Contains(line, "scope global") {
			return IPAddr{}, false
		}
		return IPAddr{Iface: f[1], Addr: f[3]}, true
	}
	// ip addr（无 -o，BusyBox）: "2: eth0: <BROADCAST,...> mtu 1500 ..." 记网卡名
	if len(f) >= 2 && strings.HasSuffix(f[0], ":") && strings.HasSuffix(f[1], ":") {
		*lastIface = strings.TrimSuffix(f[1], ":")
		if i := strings.Index(*lastIface, "@"); i >= 0 { // eth0@if2
			*lastIface = (*lastIface)[:i]
		}
		return IPAddr{}, false
	}
	// ifconfig: "eth0: flags=4163<UP>  mtu 1500" 记网卡名
	if len(f) >= 2 && strings.HasSuffix(f[0], ":") && strings.HasPrefix(f[1], "flags=") {
		*lastIface = strings.TrimSuffix(f[0], ":")
		return IPAddr{}, false
	}
	// ifconfig 地址行: "inet 10.0.0.5  netmask ..." / "inet6 2001:db8::5  prefixlen 64  scopeid 0x0<global>"
	if len(f) >= 2 && (f[0] == "inet" || f[0] == "inet6") &&
		!strings.HasPrefix(f[1], "addr:") { // BusyBox 形式走下面
		if strings.Contains(line, "scope link") || strings.Contains(line, "scope host") {
			return IPAddr{}, false
		}
		if f[0] == "inet6" && !strings.Contains(line, "<global>") &&
			!strings.Contains(line, "scope global") {
			return IPAddr{}, false
		}
		if *lastIface == "" || *lastIface == "lo" {
			return IPAddr{}, false
		}
		return IPAddr{Iface: *lastIface, Addr: f[1]}, true
	}
	// BusyBox ifconfig 头行: "eth0      Link encap:Ethernet  HWaddr ..."
	if len(f) >= 3 && f[1] == "Link" && strings.HasPrefix(f[2], "encap:") {
		*lastIface = f[0]
		return IPAddr{}, false
	}
	// BusyBox 地址行: "inet addr:192.168.1.5  Bcast:... Mask:..."
	//               "inet6 addr: 2001:db8::5/64 Scope:Global"
	if len(f) >= 2 && (f[0] == "inet" || f[0] == "inet6") &&
		strings.HasPrefix(f[1], "addr:") {
		addr := strings.TrimPrefix(f[1], "addr:")
		if addr == "" && len(f) >= 3 {
			addr = f[2]
		}
		if f[0] == "inet6" && !strings.Contains(line, "Scope:Global") {
			return IPAddr{}, false // Scope:Link/Host 不算 global
		}
		if *lastIface == "" || *lastIface == "lo" || addr == "" {
			return IPAddr{}, false
		}
		return IPAddr{Iface: *lastIface, Addr: addr}, true
	}
	return IPAddr{}, false
}

// Rows 弹窗两列键值表的数据，缺的项显示 -；值可多行。
func (i SysInfo) Rows() [][2]string {
	var rows [][2]string
	add := func(label, v string) {
		if v == "" {
			v = "-"
		}
		rows = append(rows, [2]string{label, v})
	}
	add("主机名", i.Hostname)
	add("系统", i.OS)
	add("内核", i.Kernel)
	add("架构", i.Arch)
	cpu := i.CPUModel
	if i.Cores > 0 {
		if cpu != "" {
			cpu += fmt.Sprintf("\n%d 核", i.Cores)
		} else {
			cpu = fmt.Sprintf("%d 核", i.Cores)
		}
	}
	add("处理器", cpu)
	mem, swap, up := "", "", ""
	if i.MemTotalKB > 0 {
		mem = Bytes(float64(i.MemTotalKB) * 1024)
	}
	if i.SwapTotalKB > 0 {
		swap = Bytes(float64(i.SwapTotalKB) * 1024)
	}
	if i.Uptime > 0 {
		up = Duration(i.Uptime)
	}
	add("内存", mem)
	add("交换", swap)
	add("运行时间", up)
	var ipLines []string
	for _, ip := range i.IPs {
		ipLines = append(ipLines, ip.Iface+"  "+ip.Addr)
	}
	add("IP 地址", strings.Join(ipLines, "\n"))
	var diskLines []string
	for _, d := range i.Disks {
		line := d.Name + "  " + Bytes(float64(d.Bytes))
		if d.Model != "" {
			line += "  " + d.Model
		}
		diskLines = append(diskLines, line)
	}
	add("硬盘", strings.Join(diskLines, "\n"))
	return rows
}

// Format 复制到剪贴板的纯文本版。
func (i SysInfo) Format() string {
	var lines []string
	for _, r := range i.Rows() {
		lines = append(lines, r[0]+"："+strings.ReplaceAll(r[1], "\n", "\n    "))
	}
	return strings.Join(lines, "\n")
}
