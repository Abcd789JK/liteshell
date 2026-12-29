package monitor

import "testing"

func TestParseGuestNotDoubleCountedAndNaN(t *testing.T) {
	out := "===STAT===\ncpu  100 0 0 100 0 0 0 0 50 0\n===MEM===\nMemTotal: 1000 kB\nMemAvailable: 500 kB\n===NET===\n eth0: 100 0 0 0 0 0 0 0 200 0 0 0 0 0 0 0\n===LOAD===\nNaN +Inf 1.5 1/2 3\n===UPTIME===\nNaN 0\n"
	s, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUTotal != 200 {
		t.Fatalf("CPUTotal=%d want 200 (guest 不重复)", s.CPUTotal)
	}
	if s.Load[0] != 0 || s.Load[1] != 0 || s.Uptime != 0 {
		t.Fatalf("NaN/Inf 未净化: %+v %v", s.Load, s.Uptime)
	}
}
