package main

import (
	"errors"
	"testing"
)

// 采集偶发失败保留上次数据不闪断开态，连败到阈值才标注过期，
// 恢复成功清零后标注消失。
func TestMonitorFailKeepsLastGood(t *testing.T) {
	st := &monState{lastGood: &monView{host: "192.0.2.10", hasData: true, uptime: "4 天"}}
	for i := 1; i < monStaleAfter; i++ {
		v := st.failView("192.0.2.10")
		if !v.hasData || v.uptime != "4 天" {
			t.Fatalf("第 %d 次失败应保留上次数据: %+v", i, v)
		}
		if v.status != "" || v.stale {
			t.Errorf("第 %d 次失败不该标注过期: status=%q stale=%v", i, v.status, v.stale)
		}
	}
	v := st.failView("192.0.2.10")
	if !v.hasData {
		t.Fatal("连败到阈值仍应显示上次数据")
	}
	if v.status != "数据更新失败，显示上次数据" || !v.stale {
		t.Errorf("连败 %d 次应标注过期: status=%q stale=%v", monStaleAfter, v.status, v.stale)
	}
	// 上次快照本身不被失败路径改脏。
	if st.lastGood.status != "" {
		t.Errorf("lastGood 被改脏: %q", st.lastGood.status)
	}
	// 恢复成功（monitorLoop 里清零）后下一次偶发失败重新静默。
	st.fails, st.lastGood = 0, &monView{host: "192.0.2.10", hasData: true, uptime: "4 天"}
	if v := st.failView("192.0.2.10"); v.status != "" || v.stale {
		t.Errorf("恢复后偶发失败应静默: status=%q stale=%v", v.status, v.stale)
	}
}

// 从没成功过时失败仍出采集失败占位，不假装有数据。
func TestMonitorFailNoLastGood(t *testing.T) {
	st := &monState{}
	v := st.failView("192.0.2.10")
	if v.hasData || v.status == "" {
		t.Errorf("无上次数据应出失败占位: %+v", v)
	}
}

// 目录打开失败文案按错误类型分，原始错误单独返回不拼正文。
func TestDirOpenError(t *testing.T) {
	cases := []struct {
		dir, raw, want string
	}{
		{"/lost+found", "permission denied", "没有权限打开 lost+found"},
		{"/etc/nope", "no such file or directory", "路径不存在：/etc/nope"},
		{"/etc/hosts", "not a directory", "hosts 不是目录"},
		{"/etc", "connection reset", "打不开 etc，点刷新重试"},
		{"", "connection reset", "目录打开失败，点刷新重试"},
	}
	for _, c := range cases {
		text, detail := dirOpenError(c.dir, errors.New(c.raw))
		if text != c.want {
			t.Errorf("dirOpenError(%q, %q) = %q, want %q", c.dir, c.raw, text, c.want)
		}
		if detail != c.raw {
			t.Errorf("原始错误应单独返回: %q, want %q", detail, c.raw)
		}
	}
}
