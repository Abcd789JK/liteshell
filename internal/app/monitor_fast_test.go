package app

import (
	"strings"
	"testing"
	"time"
)

// 跟随 cd 合并进监控同一次 exec：一轮一个通道；关掉不带 CWD 段。
func TestMonCommandMergesCwd(t *testing.T) {
	cmd := monCommand(false, true)
	if !strings.Contains(cmd, "===CWD===") || !strings.Contains(cmd, "SELF $$") {
		t.Errorf("跟随 cd 应合并 CWD 段，实得 %q", cmd)
	}
	if strings.Contains(cmd, "df -Pk") {
		t.Error("快频轮不应带 df")
	}
	if cmd := monCommand(true, false); strings.Contains(cmd, "===CWD===") {
		t.Error("跟随 cd 关闭不应带 CWD 段")
	} else if !strings.Contains(cmd, "df -Pk") {
		t.Error("慢频轮应带 df")
	}
}

// 合并输出拆回监控段与 CWD 段；没带 CWD 时整段都是监控。
func TestSplitMonCwd(t *testing.T) {
	mon, cwd := splitMonCwd("===STAT===\ncpu 1 2\n===CWD===\nSELF 42\n1\tstat\t/root\n")
	if !strings.Contains(mon, "===STAT===") || strings.Contains(mon, "SELF") {
		t.Errorf("监控段拆错: %q", mon)
	}
	if !strings.HasPrefix(cwd, "SELF 42") {
		t.Errorf("CWD 段拆错: %q", cwd)
	}
	mon, cwd = splitMonCwd("===STAT===\ncpu 1 2\n")
	if cwd != "" || !strings.Contains(mon, "cpu") {
		t.Errorf("无 CWD 段应原样返回，mon=%q cwd=%q", mon, cwd)
	}
}

// 周期锚定与补采调度：采样耗时从等待扣除；首轮后 600ms 补采；
// 间隔关闭只等唤醒，但补采轮照常。
func TestMonNextWait(t *testing.T) {
	cases := []struct {
		name       string
		interval   int
		elapsed    time.Duration
		boost      bool // 下一轮是补采轮
		wantWait   time.Duration
		wantWakeUp bool // 只等唤醒（不设定时）
	}{
		{"2秒档采样300ms", 2, 300 * time.Millisecond, false, 1700 * time.Millisecond, false},
		{"采样超时不负等待", 2, 3 * time.Second, false, 0, false},
		{"补采600ms锚定", 2, 200 * time.Millisecond, true, 400 * time.Millisecond, false},
		{"补采采样已超时立即", 2, 900 * time.Millisecond, true, 0, false},
		{"间隔关闭只等唤醒", 0, 100 * time.Millisecond, false, 0, true},
		{"间隔关闭补采照常", 0, 100 * time.Millisecond, true, 500 * time.Millisecond, false},
	}
	for _, tc := range cases {
		wait, wakeOnly := monNextWait(tc.interval, tc.elapsed, tc.boost)
		if wait != tc.wantWait || wakeOnly != tc.wantWakeUp {
			t.Errorf("%s: 得 (%v,%v)，want (%v,%v)", tc.name, wait, wakeOnly, tc.wantWait, tc.wantWakeUp)
		}
	}
}
